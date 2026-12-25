// Keep the original order for seeded agent, member and channel identities.
// The picker may grow without changing the look of existing conversations.
export const BASE_COLORS = [
  "#3987e5", "#e5484d", "#ef8a45", "#f2b33d", "#8bc34a", "#24b07e",
  "#1fb5a8", "#2db7f5", "#5b8def", "#3a4aa8", "#6c6cf0", "#8b7cf6",
  "#d651c8", "#f07aa8", "#b8314f", "#9a6a3f", "#d8b98a", "#9b9ba3",
];
export const BASE_SHAPES = ["sq", "circle", "blob", "pill", "diamond", "hex", "tri", "drop", "shield", "oct", "flower", "spark", "ticket", "cat", "ghost", "cloud", "bean", "star"] as const;
export const BASE_FACES = ["eyes", "dots", "smile", "glasses", "sleepy", "visor", "cyclops"] as const;

export const FACES = [...BASE_FACES, "wink", "laugh", "love", "stars", "cool", "kitty", "awe"] as const;
export type Face = (typeof FACES)[number];

// Each new silhouette has a ready-to-wear look. Its colour and expression
// are ordinary agent fields and can be mixed with any of the classics.
export const CREW = [
  { shape: "bunny", color: "#ffafd5", face: "wink" },
  { shape: "fox", color: "#ff702e", face: "kitty" },
  { shape: "dino", color: "#41d6a3", face: "laugh" },
  { shape: "planet", color: "#8653ec", face: "stars" },
  { shape: "bot", color: "#3264da", face: "visor" },
  { shape: "pudding", color: "#ffcd48", face: "dots" },
  { shape: "sprout", color: "#b7e668", face: "smile" },
  { shape: "axolotl", color: "#ff86aa", face: "awe" },
  { shape: "bee", color: "#ffad21", face: "glasses" },
  { shape: "whale", color: "#398ed0", face: "wink" },
  { shape: "shroom", color: "#ff625e", face: "eyes" },
  { shape: "toast", color: "#ffd39c", face: "cool" },
  { shape: "jelly", color: "#bd97fa", face: "love" },
  { shape: "pup", color: "#ce844c", face: "dots" },
  { shape: "ufo", color: "#16a4b4", face: "cyclops" },
  { shape: "peach", color: "#ffa08c", face: "kitty" },
  { shape: "cub", color: "#936249", face: "sleepy" },
  { shape: "flame", color: "#f33d73", face: "cool" },
] as const satisfies readonly { shape: string; color: string; face: Face }[];

export type Creature = (typeof CREW)[number]["shape"];
export type ClassicShape = (typeof BASE_SHAPES)[number];
export type Shape = Creature | ClassicShape;
export const SHAPES = [...BASE_SHAPES, ...CREW.map((c) => c.shape)];
export const COLORS = [...BASE_COLORS, ...CREW.map((c) => c.color)];

export type CharacterLook = { shape: Shape; face: Face; color: string };
type ExistingLook = { shape?: string; face?: string; color?: string };

function shuffled<T>(values: readonly T[]): T[] {
  const a = [...values];
  for (let i = a.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1));
    [a[i], a[j]] = [a[j], a[i]];
  }
  return a;
}

export function randomCharacter(current?: ExistingLook): CharacterLook {
  const choices = CREW.filter((x) => x.shape !== current?.shape);
  return choices[Math.floor(Math.random() * choices.length)];
}

// Draw once for the whole gallery, before filtering. Each round uses every
// silhouette and colour once. Rotate colours on later rounds to avoid twins.
export function assignLooks<K extends string>(keys: readonly K[], existing: readonly ExistingLook[] = []) {
  const used = new Set(existing.map((x) => [x.shape, x.face, x.color?.toLowerCase()].join()));
  const colors = shuffled(BASE_COLORS);
  const faces = shuffled(FACES);
  const classics = shuffled(BASE_SHAPES).map((shape, i) => ({ shape, color: colors[i], face: faces[i % faces.length] }));
  const presets = shuffled(CREW);
  // Give the three featured slots full illustrations. Mix both collections
  // in the remaining slots so no template is locked to a particular style.
  const deck = [...presets.slice(0, 3), ...shuffled([...presets.slice(3), ...classics])];
  const result = {} as Record<K, CharacterLook>;
  keys.forEach((key, i) => {
    const round = Math.floor(i / deck.length);
    const { shape, face } = deck[i % deck.length];
    const color = deck[(i + round) % deck.length].color;
    const first = round ? faces[i % faces.length] : face;
    const expression = [first, ...faces].find((f) => !used.has([shape, f, color].join())) ?? first;
    result[key] = { shape, face: expression, color };
    used.add([shape, expression, color].join());
  });
  return result;
}
