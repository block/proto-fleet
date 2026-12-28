package deployment

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"strings"
)

func applyFirewall(ctx context.Context, config NodeConfig, templatePath string) error {
	template, err := os.ReadFile(templatePath)
	if err != nil {
		return fmt.Errorf("read firewall template: %w", err)
	}
	rules, err := renderFirewall(string(template), config)
	if err != nil {
		return err
	}
	// Keep an existing ruleset active until nft atomically commits its replacement.
	_, _ = runCommand(ctx, "sudo", "nft", "add", "table", "inet", "proto_fleet_ha")
	replacement := firewallReplacement(rules)
	if err := runWithInput(ctx, replacement, "sudo", "nft", "-c", "-f", "-"); err != nil {
		return fmt.Errorf("validate HA firewall: %w", err)
	}
	if err := runWithInput(ctx, replacement, "sudo", "nft", "-f", "-"); err != nil {
		return fmt.Errorf("apply HA firewall: %w", err)
	}
	return nil
}

func firewallReplacement(rules string) string {
	return "delete table inet proto_fleet_ha\n" + rules
}

func renderFirewall(template string, config NodeConfig) (string, error) {
	miningSubnets := resolveFirewallMiningSubnets(config)
	allowBridge := config.isDatabaseNode() && miningSubnets != "" && (config.usesVIP() || config.externalEndpoint())

	lines := strings.Split(template, "\n")
	filtered := make([]string, 0, len(lines))
	inMiningSet := false
	for _, line := range lines {
		if config.externalEndpoint() && (strings.Contains(line, "ip protocol vrrp") || strings.Contains(line, "# Trust VRRP")) {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if !allowBridge {
			if strings.HasPrefix(trimmed, "set mining_networks") {
				inMiningSet = true
				continue
			}
			if inMiningSet {
				if trimmed == "}" {
					inMiningSet = false
				}
				continue
			}
			if strings.Contains(line, "@mining_networks") {
				continue
			}
		} else if config.externalEndpoint() && strings.Contains(line, "@mining_networks") {
			indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
			line = indent + "ip saddr @mining_networks tcp dport 24000-28999 accept"
		}
		filtered = append(filtered, line)
	}
	template = strings.Join(filtered, "\n")

	replacements := []string{
		"${HA_DB_A_IP}", config.DatabaseAIP,
		"${HA_DB_B_IP}", config.DatabaseBIP,
		"${HA_DCS_C_IP}", config.WitnessIP,
		"${HA_NODE_IP}", config.NodeIP,
		"${HA_NETWORK_INTERFACE}", config.NetworkInterface,
	}
	if config.VirtualIP != "" {
		replacements = append(replacements, "${HA_VIRTUAL_IP}", config.VirtualIP)
	}
	if miningSubnets != "" {
		replacements = append(replacements, "${HA_MINING_SUBNETS}", miningSubnets)
	}
	rules := strings.NewReplacer(replacements...).Replace(template)
	if strings.Contains(rules, "${") {
		return "", fmt.Errorf("firewall template contains an unresolved placeholder")
	}
	return rules, nil
}

func resolveFirewallMiningSubnets(config NodeConfig) string {
	raw := strings.TrimSpace(config.MiningSubnets)
	if raw == "" && config.usesVIP() && config.NetworkInterface != "" && config.NodeIP != "" {
		if nodeIP, err := netip.ParseAddr(config.NodeIP); err == nil {
			if prefixes, pErr := interfaceIPv4Prefixes(config.NetworkInterface); pErr == nil {
				raw = vipMiningSubnet(nodeIP, prefixes)
			}
		}
	}
	if raw == "" {
		return ""
	}
	var formatted []string
	for part := range strings.SplitSeq(raw, ",") {
		cidr := strings.TrimSpace(part)
		if cidr != "" {
			formatted = append(formatted, cidr)
		}
	}
	return strings.Join(formatted, ", ")
}

func runWithInput(ctx context.Context, input, name string, args ...string) error {
	name, args = withoutRedundantSudo(os.Geteuid(), name, args)
	command := exec.CommandContext(ctx, name, args...)
	command.Stdin = strings.NewReader(input)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("run %s: %s", name, commandError(output, err))
	}
	return nil
}
