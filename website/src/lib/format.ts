// formatDuration says how long something took, from milliseconds: "320ms",
// "4.2s", "3m 12s", "2h 5m". A trace span and an agent run read the same way.
export function formatDuration(ms: number): string {
  const total = Math.max(0, ms);
  if (total < 1000) return `${Math.round(total)}ms`;
  if (total < 60000) return `${Number((total / 1000).toFixed(1))}s`;
  const seconds = Math.round(total / 1000);
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m ${seconds % 60}s`;
  return `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
}

// formatTokens is a token count in a compact form the owner can compare at a
// glance: "950", "42K", "1.2M".
export function formatTokens(tokens: number): string {
  return new Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 }).format(tokens);
}
