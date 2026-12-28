import { useMemo } from "react";
import { leaveTo } from "../../router";
import { teamOf } from "../../api";
import { getState, isChat, openNewAgent, openSession, setDraftState, useStore } from "../../store";
import { colorFor } from "../Avatar";
import { ListToggle } from "../Header";
import { liveMember } from "./layout";
import { Office, type StageFactory } from "./Office";

function draft(session: string, text: string) {
  const prev = getState().drafts[session];
  setDraftState(session, prev ? prev + "\n\n" + text : text);
  openSession(session);
}

export default function OfficePage({ createStage }: { createStage: StageFactory }) {
  const connected = useStore((s) => s.connected);
  const agents = useStore((s) => s.agents);
  const approvals = useStore((s) => s.approvals);
  const team = useStore((s) => s.team);
  const members = useMemo(() => Object.values(agents)
    .filter((a) => !isChat(a) && !a.ephemeral && teamOf(a) === team)
    .map((a) => liveMember(a, a.color || colorFor(a.id), approvals.find((request) => request.agent === a.id))),
  [agents, approvals, team]);

  return (
    <Office createStage={createStage} key={team} connected={connected} members={members} onOpen={openSession} onDraft={draft}
      onExit={() => leaveTo("chat")} onCreate={() => openNewAgent()} sidebar={<ListToggle />} />
  );
}
