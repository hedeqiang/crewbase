import { useEffect, useState } from "react";
import {
  ArrowLeft, Armchair, Boxes, Check, Coffee, Dumbbell, Gamepad2, Mic, Monitor, Presentation, RotateCcw,
  Sprout, ArrowRight, CircleHelp, AlertTriangle,
} from "lucide-react";
import { t } from "../../i18n";
import { activityLabel } from "../../format";
import { useAgentActivity } from "../../store";
import { zones, type Member, type Occupant, type View } from "./layout";

export const icons = { work: Monitor, meet: Presentation, studio: Mic, garden: Sprout, coffee: Coffee,
  rest: Armchair, gym: Dumbbell, play: Gamepad2, all: Boxes };

export function Status({ person }: { person: Occupant }) {
  const activity = useAgentActivity(person.agent);
  return <span className="of-status" data-status={person.status}>
    {person.status === "failed" ? <AlertTriangle size={13} /> : person.status === "waiting" ?
      <CircleHelp size={13} /> : <i />}{activityLabel(person.activity ?? activity)}
  </span>;
}

const templates = ["plan", "ideas", "script", "review"] as const;

export function TaskForm({ people, initial, view, onDraft }: {
  people: Member[]; initial?: string; view: View; onDraft: (session: string, text: string) => void;
}) {
  const [id, setId] = useState(initial ?? people[0]?.id);
  const person = people.find(p => p.id === id);
  const [text, setText] = useState("");
  const [template, setTemplate] = useState<typeof templates[number] | null>(view === "studio" ? "script" : view === "meet" ? "ideas" : null);
  const instruction = template ? t(`office.${template}Text`) : "";
  const session = person?.agent?.session;
  return <form className="of-task" onSubmit={e => {
    e.preventDefault();
    if (session && text.trim()) onDraft(session, [instruction, text.trim()].filter(Boolean).join("\n\n"));
  }}>
    <label>{t("office.assign")}
      <select value={person ? id : ""} onChange={e => setId(e.target.value)}>
        {!person && <option value="" disabled>{t("office.assign")}</option>}
        {people.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
      </select>
    </label>
    <div className="of-templates">
      {templates.map(key => <button key={key} type="button" aria-pressed={key === template}
        onClick={() => setTemplate(template === key ? null : key)}>{t(`office.${key}`)}</button>)}
    </div>
    {instruction && <p>{instruction}</p>}
    <textarea autoFocus rows={5} placeholder={t("office.prompt")} aria-label={t("office.prompt")} value={text} onChange={e => setText(e.target.value)} />
    <p>{t("office.hint")}</p>
    <button type="submit" className="of-open" disabled={!text.trim() || !session}>{t("office.draft")}<ArrowRight size={15} /></button>
  </form>;
}

function deal() {
  const cards = [...zones.slice(0, 6), ...zones.slice(0, 6)];
  for (let i = cards.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1));
    [cards[i], cards[j]] = [cards[j], cards[i]];
  }
  return cards;
}

export function Arcade({ close }: { close: () => void }) {
  const [cards, setCards] = useState(deal);
  const [found, setFound] = useState<number[]>([]);
  const [flips, setFlips] = useState<number[]>([]);
  const [turns, setTurns] = useState(0);
  useEffect(() => {
    if (flips.length !== 2) return;
    const timer = setTimeout(() => setFlips([]), 860);
    return () => clearTimeout(timer);
  }, [flips]);

  function flip(i: number) {
    if (flips.length === 2 || flips.includes(i) || found.includes(i)) return;
    if (!flips.length) return setFlips([i]);
    setTurns(turns + 1);
    if (cards[flips[0]] === cards[i]) {
      setFound([...found, flips[0], i]);
      setFlips([]);
    } else setFlips([flips[0], i]);
  }
  return <>
    <p aria-live="polite">{t(found.length === cards.length ? "office.match" : "office.moves", { n: turns })}</p>
    <div className="of-tiles">
      {cards.map((key, i) => {
        const face = found.includes(i) || flips.includes(i);
        const Icon = icons[key];
        return <button key={i} data-zone={key} aria-label={face ? t(`office.${key}`) : t("office.card", { n: i + 1 })}
          aria-pressed={face} disabled={found.includes(i)} onClick={() => flip(i)}>
          {face ? <Icon size={24} /> : <Gamepad2 size={19} />}{found.includes(i) && <Check size={12} />}
        </button>;
      })}
    </div>
    <div className="of-console">
      <button onClick={close}><ArrowLeft size={16} />{t("common.back")}</button>
      <button onClick={() => { setCards(deal()); setFound([]); setTurns(0); setFlips([]); }}>
      <RotateCcw size={15} />{t("office.again")}
      </button>
    </div>
  </>;
}
