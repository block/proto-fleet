#!/usr/bin/env bash
set -euo pipefail

HA_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# Keep the test's rules and sockets out of the host network namespace.
exec unshare --net python3 - "${HA_DIR}/firewall.nft.tmpl" <<'PY'
import os
import socket
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

TEMPLATE_PATH = Path(sys.argv.pop())

subprocess.run(["ip", "link", "set", "lo", "up"], check=True)
subprocess.run(["ip", "link", "add", "mining0", "type", "veth", "peer", "name", "mining_peer"], check=True)
subprocess.run(["ip", "link", "add", "other0", "type", "veth", "peer", "name", "other_peer"], check=True)

subprocess.run(["ip", "addr", "add", "10.40.0.11/24", "dev", "mining0"], check=True)
subprocess.run(["ip", "addr", "add", "10.40.0.100/32", "dev", "mining0"], check=True)
subprocess.run(["ip", "link", "set", "mining0", "up"], check=True)

subprocess.run(["ip", "addr", "add", "198.51.100.11/24", "dev", "other0"], check=True)
subprocess.run(["ip", "link", "set", "other0", "up"], check=True)


def render_rules(node_ip: str) -> str:
    rules = TEMPLATE_PATH.read_text()
    for name, value in {
        "HA_DB_A_IP": "127.0.0.1",
        "HA_DB_B_IP": "127.0.0.2",
        "HA_DCS_C_IP": "127.0.0.3",
        "HA_NODE_IP": node_ip,
        "HA_VIRTUAL_IP": "10.40.0.100",
        "HA_NETWORK_INTERFACE": "mining0",
        "HA_MINING_SUBNETS": "10.40.0.0/24",
    }.items():
        rules = rules.replace("${" + name + "}", value)
    return rules


def apply_rules(node_ip: str) -> None:
    subprocess.run(["nft", "add", "table", "inet", "proto_fleet_ha"], check=True)
    replacement = "delete table inet proto_fleet_ha\n" + render_rules(node_ip)
    subprocess.run(["nft", "-f", "-"], input=replacement, text=True, check=True)


def start_peer_namespace(peer_dev: str, peer_cidr: str, extra_routes: list[list[str]]) -> subprocess.Popen:
    ready_file = tempfile.NamedTemporaryFile(delete=False)
    ready_file.close()
    proc = subprocess.Popen(
        [
            "unshare",
            "--net",
            "python3",
            "-c",
            (
                "import pathlib, sys, time\n"
                "pathlib.Path(sys.argv[1]).write_text('ready')\n"
                "time.sleep(120)\n"
            ),
            ready_file.name,
        ]
    )
    while Path(ready_file.name).read_text() != "ready":
        if proc.poll() is not None:
            raise RuntimeError("peer namespace exited prematurely")
    os.unlink(ready_file.name)

    nsenter = ["nsenter", f"--net=/proc/{proc.pid}/ns/net"]
    subprocess.run(["ip", "link", "set", peer_dev, "netns", str(proc.pid)], check=True)
    subprocess.run([*nsenter, "ip", "link", "set", "lo", "up"], check=True)
    subprocess.run([*nsenter, "ip", "addr", "add", peer_cidr, "dev", peer_dev], check=True)
    subprocess.run([*nsenter, "ip", "link", "set", peer_dev, "up"], check=True)
    for route in extra_routes:
        subprocess.run([*nsenter, "ip", "route", "add", *route], check=True)
    return proc


def dial_from_namespace(pid: int, host: str, port: int, source_ip: str = "", timeout: float = 0.6) -> bytes:
    code = (
        "import socket, sys\n"
        "host, port, src, timeout = sys.argv[1], int(sys.argv[2]), sys.argv[3], float(sys.argv[4])\n"
        "with socket.socket() as s:\n"
        "    s.settimeout(timeout)\n"
        "    if src:\n"
        "        s.bind((src, 0))\n"
        "    s.connect((host, port))\n"
        "    sys.stdout.buffer.write(s.recv(1))\n"
    )
    res = subprocess.run(
        ["nsenter", f"--net=/proc/{pid}/ns/net", "python3", "-c", code, host, str(port), source_ip, str(timeout)],
        capture_output=True,
        check=True,
    )
    return res.stdout


apply_rules("10.40.0.11")


class FirewallTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.miner_ns = start_peer_namespace(
            "mining_peer",
            "10.40.0.50/24",
            [["198.51.100.99/32", "dev", "mining_peer"]],
        )
        subprocess.run(
            ["nsenter", f"--net=/proc/{cls.miner_ns.pid}/ns/net", "ip", "addr", "add", "198.51.100.99/32", "dev", "mining_peer"],
            check=True,
        )
        cls.other_ns = start_peer_namespace(
            "other_peer",
            "198.51.100.50/24",
            [["10.40.0.100/32", "via", "198.51.100.11", "dev", "other_peer"]],
        )

    @classmethod
    def tearDownClass(cls):
        for proc in (getattr(cls, "miner_ns", None), getattr(cls, "other_ns", None)):
            if proc is not None:
                proc.terminate()
                proc.wait(timeout=5)

    def test_patroni_replies_reach_ephemeral_debug_port(self):
        with socket.socket() as server:
            server.bind(("127.0.0.1", 8008))
            server.listen()
            server.settimeout(2)
            for port in (39999, 40000):
                with self.subTest(source_port=port), socket.socket() as client:
                    client.settimeout(2)
                    client.bind(("127.0.0.2", port))
                    client.connect(server.getsockname())
                    connection, _ = server.accept()
                    with connection:
                        connection.sendall(b"x")
                        self.assertEqual(client.recv(1), b"x")

    def test_new_debug_connections_remain_blocked(self):
        with socket.socket() as server, socket.socket() as client:
            server.bind(("127.0.0.1", 40000))
            server.listen()
            client.settimeout(0.5)
            client.bind(("127.0.0.2", 0))
            with self.assertRaises(TimeoutError):
                client.connect(server.getsockname())

    def test_sv2_bridge_allows_mining_network_and_failover_and_blocks_other_networks(self):
        with socket.socket() as server:
            server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            server.bind(("0.0.0.0", 24000))
            server.listen()
            server.settimeout(2)

            # 1. Local loopback readiness check succeeds.
            with socket.socket() as probe:
                probe.settimeout(1)
                probe.connect(("127.0.0.1", 24000))
                conn, _ = server.accept()
                conn.close()

            # 2. Miner on mining0 within 10.40.0.0/24 reaches the VIP listener.
            import threading

            def serve_once():
                conn, _ = server.accept()
                with conn:
                    conn.sendall(b"m")

            t = threading.Thread(target=serve_once)
            t.start()
            self.assertEqual(dial_from_namespace(self.miner_ns.pid, "10.40.0.100", 24000, "10.40.0.50", 2.0), b"m")
            t.join(timeout=2)

            # 3. Other network interface (other0) cannot reach either other0 IP or VIP on bridge port.
            for dest in ("198.51.100.11", "10.40.0.100"):
                with self.subTest(blocked_other_interface_dest=dest):
                    with self.assertRaises(subprocess.CalledProcessError):
                        dial_from_namespace(self.other_ns.pid, dest, 24000, "198.51.100.50", 0.5)

            # 4. Non-mining source IP on mining0 is blocked, and direct node IP (non-VIP) is blocked.
            with self.assertRaises(subprocess.CalledProcessError):
                dial_from_namespace(self.miner_ns.pid, "10.40.0.100", 24000, "198.51.100.99", 0.5)
            with self.assertRaises(subprocess.CalledProcessError):
                dial_from_namespace(self.miner_ns.pid, "10.40.0.11", 24000, "10.40.0.50", 0.5)

            # 5. Simulate HA VIP failover to ha-b (10.40.0.12) and verify miner reconnects to VIP.
            subprocess.run(["ip", "addr", "del", "10.40.0.100/32", "dev", "mining0"], check=True)
            subprocess.run(["ip", "addr", "del", "10.40.0.11/24", "dev", "mining0"], check=True)
            subprocess.run(["ip", "addr", "add", "10.40.0.12/24", "dev", "mining0"], check=True)
            subprocess.run(["ip", "addr", "add", "10.40.0.100/32", "dev", "mining0"], check=True)
            apply_rules("10.40.0.12")

            t2 = threading.Thread(target=serve_once)
            t2.start()
            self.assertEqual(dial_from_namespace(self.miner_ns.pid, "10.40.0.100", 24000, "10.40.0.50", 2.0), b"m")
            t2.join(timeout=2)


unittest.main()
PY
