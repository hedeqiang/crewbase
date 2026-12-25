import "../styles/avatar-editor.css";
import { Boxes, Dices, Smile } from "lucide-react";
import { useState, type CSSProperties } from "react";
import { CREW, type CharacterLook } from "../lib/avatarLooks";
import type { AgentView, ModelRef } from "../api";
import { providerName, shortModel } from "../format";
import { useStore } from "../store";
import { t, type Key } from "../i18n";
import { AVATAR_VENDORS, markName, vendorFamily } from "./ProviderMark";
import { Segments } from "./Segments";
import { AvatarRaw, COLORS, FACES, SHAPES, VendorTile, colorFor, modelMark, monogram, useLiveModel, type Look } from "./Avatar";

type LookControl = { look: Look; onChange: (p: Look) => void };

function other(options: readonly string[], current: string) {
  const choices = options.filter((value) => value !== current);
  return choices[Math.floor(Math.random() * choices.length)];
}

/** Change all three character traits together, leaving model preferences intact. */
export function RandomLookButton({ look, onChange, compact = false }: LookControl & { compact?: boolean }) {
  if (look.avatar === "vendor") return null;
  const shuffle = () => onChange({
    color: other(COLORS, (look.color || COLORS[0]).toLowerCase()),
    shape: other(SHAPES, look.shape || "sq"),
    face: other(FACES, look.face || "eyes"),
  });
  return (
    <button type="button" className="btn sm na-dice" onClick={shuffle} title={t("na.random")} aria-label={t("na.random")}>
      <Dices size={14} aria-hidden />
      {!compact && <span>{t("na.random")}</span>}
    </button>
  );
}

/** The avatar editor: a style switch (角色: shape, face and colour | 模型:
 *  a vendor mark, or 跟随模型), then that style's choices. Each choice is
 *  reported at once; switching style keeps the other style's picks. */
export function AvatarEditor({ look, name, live, onChange }: LookControl & { name?: string; live: ModelRef | null }) {
  const models = useStore((s) => s.models);
  const vendorStyle = look.avatar === "vendor";
  const color = look.color || COLORS[0];
  const shape = look.shape || "sq";
  const face = look.face || "eyes";
  const liveKey = modelMark(live);
  const liveName = live ? shortModel(models, live) : "";
  const letter = live ? providerName(live.provider).charAt(0).toUpperCase() : monogram(name);
  const mismatch = !!look.vendor && !!liveKey && vendorFamily(look.vendor) !== vendorFamily(liveKey);
  return (
    <div className="lookpick">
      <div className="avstyle">
        <Segments role="radiogroup" aria-label={t("av.style")}>
          <button type="button" role="radio" aria-checked={!vendorStyle} aria-pressed={!vendorStyle} onClick={() => vendorStyle && onChange({ avatar: "" })}>
            <Smile size={13} />
            {t("av.styleRole")}
          </button>
          <button type="button" role="radio" aria-checked={vendorStyle} aria-pressed={vendorStyle} onClick={() => !vendorStyle && onChange({ avatar: "vendor" })}>
            <Boxes size={13} />
            {t("av.styleModel")}
          </button>
        </Segments>
        <RandomLookButton look={look} onChange={onChange} />
      </div>
      {!vendorStyle ? (
        <CharacterPicker name={name} color={color.toLowerCase()} onChange={onChange}
          shape={SHAPES.find((v) => v === shape) ?? "sq"} face={FACES.find((v) => v === face) ?? "eyes"} />
      ) : (
        <>
          <div className="lookhero vhero">
            <VendorTile icon={look.vendor || liveKey} size={64} letter={letter} />
            <div className="vcap">
              <b>{look.vendor ? markName(look.vendor) : t("av.follow")}</b>
              <span className={mismatch ? "warn" : undefined}>
                {look.vendor
                  ? mismatch
                    ? t("av.mismatchShort", { model: liveName })
                    : t("av.fixedHint")
                  : liveName
                    ? t("av.followNow", { model: liveName })
                    : t("av.followNone")}
              </span>
            </div>
          </div>
          <button type="button" className="vfollow" aria-pressed={!look.vendor} onClick={() => onChange({ vendor: "" })}>
            <VendorTile icon={liveKey} size={30} letter={letter} auto />
            <span className="g">
              <b>{t("av.follow")}</b>
              <span>{t("av.followDesc")}</span>
            </span>
          </button>
          {AVATAR_VENDORS.map((g) => (
            <div className="vgrp" key={g.group}>
              <div className="vgrph">{t(`av.group.${g.group}` as Key)}</div>
              <div className="vgrid" role="radiogroup" aria-label={t(`av.group.${g.group}` as Key)}>
                {g.keys.map((k) => (
                  <button key={k} type="button" className="shp vpick" aria-pressed={look.vendor === k} aria-label={markName(k)} title={markName(k)} onClick={() => onChange({ vendor: k })}>
                    <VendorTile icon={k} size={26} />
                  </button>
                ))}
              </div>
            </div>
          ))}
        </>
      )}
    </div>
  );
}

/** The look of an existing agent; each click saves. */
export function LookPicker({ agent, onChange }: { agent: AgentView; onChange: (p: Look) => void }) {
  const live = useLiveModel(agent);
  return <AvatarEditor look={{ ...agent, color: agent.color || colorFor(agent.id) }} name={agent.name} live={live} onChange={onChange} />;
}

const tabs = ["av.picks", "na.shape", "na.face", "na.color"] as const;
const colorStyle = (c: string) => ({ "--c": c } as CSSProperties);

// Group nearby hues in the editor without changing the seeded identity order.
const palette = [...COLORS].sort((a, b) => hue(a) - hue(b));
function hue(hex: string) {
  const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16));
  const hi = Math.max(r, g, b);
  const delta = hi - Math.min(r, g, b);
  if (delta < 10) return 6;
  const h = hi === r ? (g - b) / delta : hi === g ? 2 + (b - r) / delta : 4 + (r - g) / delta;
  return (h + 6) % 6;
}

function CharacterPicker({ shape, face, color, name, onChange }: CharacterLook & Pick<LookControl, "onChange"> & { name?: string }) {
  const [tab, setTab] = useState<(typeof tabs)[number]>("av.picks");
  const options = tab === "av.picks" ? CREW
    : tab === "na.shape" ? SHAPES.map((shape) => ({ shape, face, color }))
    : tab === "na.face" ? FACES.map((face) => ({ shape, face, color })) : [];
  const size = tab === "av.picks" ? 40 : tab === "na.face" ? 34 : 28;
  return (
    <>
      <div className="lookhero av-preview" style={colorStyle(color)}>
        <AvatarRaw color={color} shape={shape} face={face} size={70} name={name} />
        <div aria-live="polite">
          <b>{t(`shape.${shape}`)}</b>
          <span>{t(`face.${face}`)}</span>
        </div>
        <button type="button" title={t("na.color")} onClick={() => setTab("na.color")}><i />{color.toUpperCase()}</button>
      </div>
      <Segments className="av-tabs" role="group" aria-label={t("na.changeLook")}>
        {tabs.map((k) => (
          <button type="button" key={k} aria-pressed={tab === k} onClick={() => setTab(k)}>{t(k)}</button>
        ))}
      </Segments>
      {tab === "na.color" ? (
        <div className="av-paint">
          <div className="na-colors" role="group" aria-label={t(tab)}>
            {palette.map((c) => (
              <button key={c} type="button" className="dotc" style={colorStyle(c)}
                aria-pressed={color === c} title={c} aria-label={c} onClick={() => onChange({ color: c })} />
            ))}
          </div>
          <CustomColor key={color} color={color} apply={(color) => onChange({ color })} />
        </div>
      ) : (
        <div className="na-shapes" data-mode={tab} role="group" aria-label={t(tab)}>
          {options.map((x) => {
            const label = tab === "na.face" ? t(`face.${x.face}`) : t(`shape.${x.shape}`);
            return (
              <button type="button" key={x.shape + x.face} className="shp" title={label} aria-label={label}
                aria-pressed={x.shape === shape && x.face === face && x.color === color}
                onClick={() => onChange(tab === "av.picks" ? x : tab === "na.shape" ? { shape: x.shape } : { face: x.face })}>
                <AvatarRaw {...x} size={size} animated={false} />
                {tab === "na.face" && <span>{label}</span>}
              </button>
            );
          })}
        </div>
      )}
    </>
  );
}

// Existing agents save on every choice. Keep colour drags local until Apply.
function CustomColor({ color, apply }: { color: string; apply: (value: string) => void }) {
  const [draft, setDraft] = useState(color);
  const hex = "#" + draft.trim().replace(/^#/, "").toLowerCase();
  const valid = /^#[a-f0-9]{6}$/.test(hex);
  const changed = valid && hex !== color;
  return (
    <div className="av-custom">
      <input type="color" value={valid ? hex : color} aria-label={t("av.custom")} title={t("av.custom")} onChange={(e) => setDraft(e.target.value)} />
      <input className="fi mono" value={draft} aria-label={t("av.hex")} aria-invalid={!valid} spellCheck={false}
        onChange={(e) => setDraft(e.target.value)} onKeyDown={(e) => {
          if (e.key === "Enter" && !e.nativeEvent.isComposing) {
            e.preventDefault();
            if (changed) apply(hex);
          }
        }} />
      <button type="button" className="btn sm" disabled={!changed} onClick={() => apply(hex)}>{t("av.apply")}</button>
    </div>
  );
}
