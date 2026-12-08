import type { MinerAdapter } from "@/protoOS/api/adapters/types";
import type { CommandCapabilities } from "@/protoOS/store/contract";

/** The header offers a command unless the adapter marks it unsupported, so actions stay while the adapter resolves. */
export const offersCommand = (adapter: MinerAdapter | null | undefined, command: keyof CommandCapabilities) =>
  adapter?.commands[command] !== "unsupported";
