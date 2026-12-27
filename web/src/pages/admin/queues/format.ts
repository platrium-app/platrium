/** Names for the backends we know. Any other shows as the server calls it. */
const BACKEND_NAMES: Record<string, string> = {
  memory: "In memory",
  redis: "Redis",
  sqs: "Amazon SQS",
}

export function backendName(backend: string): string {
  return BACKEND_NAMES[backend] ?? backend
}
