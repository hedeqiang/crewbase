// Older channels retain their icon and opening suggestions.
const legacy = ["dev", "blockchain", "research", "product", "content", "ops"] as const;
export type ChannelTemplate = { id: (typeof legacy)[number] };

export function channelTemplate(id?: string): ChannelTemplate | undefined {
  const match = legacy.find((key) => key === id);
  return match ? { id: match } : undefined;
}
