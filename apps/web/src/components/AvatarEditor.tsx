import "../styles/avatar-editor.css";
import { Boxes, Dices, Smile } from "lucide-react";
import type { CSSProperties } from "react";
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
      {!compact && t("na.random")}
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
        <>
          <div className="lookhero">
            <AvatarRaw color={color} shape={shape} face={face} size={64} name={name} />
          </div>
          <div className="na-shapes" role="radiogroup" aria-label={t("na.shape")}>
            {SHAPES.map((sh) => (
              <button key={sh} type="button" className="shp" aria-pressed={shape === sh} aria-label={sh} onClick={() => onChange({ shape: sh })}>
                <AvatarRaw color={color} shape={sh} face={face} size={24} name={name} animated={false} />
              </button>
            ))}
          </div>
          <div className="na-shapes" role="radiogroup" aria-label={t("na.face")}>
            {FACES.map((fc) => (
              <button key={fc} type="button" className="shp" aria-pressed={face === fc} aria-label={t(`face.${fc}` as Key)} title={t(`face.${fc}` as Key)} onClick={() => onChange({ face: fc })}>
                <AvatarRaw color={color} shape={shape} face={fc} size={24} name={name} animated={false} />
              </button>
            ))}
          </div>
          <div className="na-colors" role="radiogroup" aria-label={t("na.color")}>
            {COLORS.map((c) => (
              <button key={c} type="button" className="dotc" style={{ ["--c" as string]: c } as CSSProperties} aria-pressed={color === c} aria-label={c} onClick={() => onChange({ color: c })} />
            ))}
          </div>
        </>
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
