import { useMemo } from "react";
import { teamOf } from "../../api";
import { isChat, openSession, useStore } from "../../store";
import { colorFor } from "../Avatar";
import { ListToggle } from "../Header";
import { Office } from "./Office";

export default function OfficePage() {
  const agents = useStore((s) => s.agents);
  const team = useStore((s) => s.team);
  const members = useMemo(() => Object.values(agents)
    .filter((a) => !isChat(a) && !a.ephemeral && teamOf(a) === team)
    .map(({ id, name, role, color, session, statusSession, status }) => ({
      id, name, role, color: color || colorFor(id), session: statusSession || session, status,
    })), [agents, team]);
  return (
    <Office key={team} members={members} onOpen={openSession} sidebar={<ListToggle />} />
  );
}
