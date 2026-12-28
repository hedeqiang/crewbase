import { useImperativeHandle, useState, type Ref } from "react";
import { ArrowLeft, ArrowLeftRight, Coffee, Feather, Fish, Hand, Heart, LoaderCircle, Milk, CupSoda, Moon } from "lucide-react";
import { t } from "../../i18n";
import { drinks, type Drink, type Member } from "./layout";
import type { CatAction, CatEvent } from "./cat";
import type { CoffeeStep } from "./coffee";

export const catMessages = {
  here: "office.here", coming: "office.coming", happy: "office.happy",
  pet: "office.catPet", feed: "office.catFeed", toy: "office.catToy",
  dozing: "office.dozing", purring: "office.purring", snack: "office.snack",
} as const;

export function DeskNap({ event, count, pet, move, close }: {
  event: CatEvent | null; count: number; pet: () => void; move: () => void; close: () => void;
}) {
  const arriving = event === "coming";
  return <div className="of-break">
    <div className="of-caption">
      <Moon size={16} /><strong>{t("office.nap")}</strong>
      <span>{t("office.bond", { n: count })}</span>
    </div>
    <p role="status">{!event || event === "here" ? t("office.settling") : t(catMessages[event])}</p>
    <div className="of-choice">
      <button aria-label={t("common.back")} title={t("common.back")} onClick={close}><ArrowLeft size={18} /></button>
      <button disabled={arriving} onClick={pet}><Hand size={17} />{t("office.pet")}</button>
      <button disabled={arriving} onClick={move}><ArrowLeftRight size={16} />{t("office.nextDesk")}</button>
    </div>
  </div>;
}

const toys = { feed: Fish, pet: Hand, toy: Feather };

export function CatCorner({ event, count, onAction, close }: {
  event: CatEvent | null; count: number; onAction: (action: CatAction) => void; close: () => void;
}) {
  return <div className="of-break">
    <div className="of-caption">
      <Heart size={15} /><strong>{t("office.cat")}</strong>
      <span>{t("office.bond", { n: count })}</span>
    </div>
    <p role="status">{!event || event === "here" ? t("office.nookHint") : t(catMessages[event])}</p>
    <div className="of-choice">
      <button aria-label={t("common.back")} title={t("common.back")} onClick={close}><ArrowLeft size={18} /></button>
      {(["feed", "pet", "toy"] as const).map(id => {
        const Icon = toys[id];
        return <button key={id} aria-pressed={event === id} onClick={() => onAction(id)}><Icon size={17} />{t(`office.${id}`)}</button>;
      })}
    </div>
  </div>;
}

const cups = { latte: Milk, black: Coffee, mocha: CupSoda };
export type CoffeeControls = {
  canGive: boolean;
  give: (id: string) => void;
  tap: (step: CoffeeStep, cup?: Drink) => void;
};

type CoffeeProps = {
  ref: Ref<CoffeeControls>;
  people: Member[];
  initial?: string;
  run: (step: CoffeeStep, drink: Drink, done: () => void) => void;
  serve: (member: Member, drink: Drink) => void;
  close: () => void;
};

export function CoffeeBar({ ref, people, initial, run, serve, close }: CoffeeProps) {
  const [recipe, setRecipe] = useState<Drink>("latte");
  const [to, setTo] = useState(initial ?? "");
  const [step, setStep] = useState<"choose" | "brew" | "ready" | "sip">("choose");
  const [sips, setSips] = useState(0);
  const busy = step === "brew" || step === "sip";
  const finished = sips === 3;
  const idle = people.filter(p => p.status === "idle");
  const recipient = idle.find(p => p.id === to);
  const drink = t(`office.${recipe}`);

  function brew(cup: Drink) {
    setRecipe(cup);
    setSips(0);
    setStep("brew");
    run("brew", cup, () => setStep("ready"));
  }

  function sip() {
    setStep("sip");
    run("sip", recipe, () => {
      setStep("ready");
      setSips(n => n + 1);
    });
  }

  const canGive = step === "ready" && !sips && idle.length > 0;
  useImperativeHandle(ref, () => ({
    canGive,
    give(id) {
      const person = idle.find(p => p.id === id);
      if (canGive && person) serve(person, recipe);
    },
    tap(target, cup) {
      if (busy) return;
      if (target === "brew" && (step === "choose" || finished)) brew(cup ?? recipe);
      if (target === "sip" && step === "ready") {
        if (finished) brew(recipe);
        else if (recipient && !sips) serve(recipient, recipe);
        else sip();
      }
    },
  }));

  return <div className="of-break">
    <div className="of-caption" role="status">
      <Coffee size={17} />
      <strong>{step === "choose" ? t("office.bar") : step === "brew" ? t("office.brewing") :
        step === "sip" ? t("office.sipping") : finished ? t("office.finish") : t("office.ready", { drink })}</strong>
      {step !== "choose" && step !== "brew" && <span className="of-level" aria-label={String(3 - sips) + "/3"}>
        {[0, 1, 2].map(i => <i key={i} data-empty={i >= 3 - sips} />)}
      </span>}
    </div>
    {canGive && <p>{t("office.dragCup")}</p>}
    {step === "choose" && <p>{t("office.machineHint")}</p>}
    {step === "choose" && <div className="of-choice">
      {drinks.map(id => {
        const Icon = cups[id];
        return <button key={id} data-cup={id} aria-pressed={recipe === id} onClick={() => setRecipe(id)}>
          <Icon size={16} />{t(`office.${id}`)}
        </button>;
      })}
    </div>}
    <div className="of-choice">
      <button aria-label={t("common.back")} title={t("common.back")} onClick={close}><ArrowLeft size={18} /></button>
      {!sips && <select aria-label={t("office.who")} title={t("office.who")} value={recipient ? to : ""} disabled={busy} onChange={e => setTo(e.target.value)}>
        <option value="">{t("office.you")}</option>
        {idle.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
      </select>}
      {busy ? <button disabled><LoaderCircle size={16} />{t(step === "sip" ? "office.sipping" : "office.brewing")}</button>
        : step === "choose" ? <button className="of-primary" onClick={() => brew(recipe)}>{t("office.brew")}</button>
        : finished ? <button className="of-primary" onClick={() => { setSips(0); setStep("choose"); }}>{t("office.another")}</button>
        : recipient && !sips ? <button className="of-primary" onClick={() => serve(recipient, recipe)}>
          <span>{t("office.give", { name: recipient.name })}</span>
        </button> : <button className="of-primary" onClick={sip}>{t("office.sip")}</button>}
    </div>
  </div>;
}
