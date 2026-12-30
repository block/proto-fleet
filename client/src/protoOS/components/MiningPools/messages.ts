export function poolPriorityDescription(subject: "your miner" | "the container") {
  return `Add up to 3 pools in order of priority. If a pool fails or is removed, ${subject} switches to the next available pool automatically.`;
}
