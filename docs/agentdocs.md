# Open Agent Artifacts

[Open Agent Artifacts](https://github.com/kadaliao/open-agent-artifacts) is a self-hosted single-binary library server where people and agents
publish and collaborate on web artifacts, dashboards, slides, whiteboards, sheets, block-level documents and databases over MCP. Crewbase connects to
it as an app (`features/agentdocs`), and can run it locally for you.

## 一键启动 (Crewbase runs it)

On macOS and Linux (the platforms upstream publishes builds for) the dialog's 一键启动 asks for the email and password the
person will sign in to the docs with, then:

1. asks GitHub for the latest release, downloads this platform's archive and its `SHA256SUMS`, and checks the archive
   against it; a release without checksums, or a file that does not match, is refused and nothing is installed;
2. unpacks only the server binary (`open-agent-artifacts`) to `<root>/apps/open-agent-artifacts/<tag>/` and runs it on `127.0.0.1` (port 8848, or a
   free one) with its data in `<root>/apps/open-agent-artifacts/data` and its log in `server.log` there; the first start creates
   the person's account using `OAA_ADMIN_EMAIL` / `OAA_ADMIN_PASSWORD`;
3. signs in once with that account to create Crewbase's admin agent (`Crewbase`, or `Crewbase-2` … when an earlier one
   exists), then connects as below. The password is not kept; the admin token is in the vault.

Crewbase restarts the server if it exits, starts it again when Crewbase starts, and stops it on quit. Disconnecting stops it
too; its data stays, so starting again asks for the account used before.

**Updates** follow upstream and happen by themselves: with the add-on update check (a minute after start, then twice a
day) Crewbase installs a newer release without asking; nothing is listed. Updating installs it the same checked way, stops the old server (pausing the comment
listeners, whose long polls would keep it open), starts the new one on the same data and removes the old binary; if the new
one does not come up, it goes back to the old one.

## Inside Crewbase

Once connected, 设置 gets an **Open Agent Artifacts** item: the whole workspace in a frame, with 在浏览器打开 and 管理.
A conversation's right panel gets a **文档** tab, and links to the docs in a conversation (an agent's 页面地址, or the
在右侧打开文档 card under an answer) open the page there, in the docs' embed mode; ⌘-click opens the browser.

The docs are shown only when they are on the same host as the page showing them (the desktop app and a browser on the
same computer), so the docs' sign-in cookie is a same-site one. For a server Crewbase runs, the person's own session from
setup is kept in the vault (`vault:crewbase/agentdocs-session`); `POST /api/agentdocs/embed` checks the browser's cookie
and, when it has none that works, sets that session as an HttpOnly `oad_session` cookie (cookies are not separated by
port, so it is the docs server's; HttpOnly keeps pages on other local ports from reading it). When the session has
expired the frame shows the docs' own sign-in once. A server elsewhere opens in the browser.

For interactive artifacts the browser checks every frame ancestor. The managed server adds Crewbase’s bound loopback origin to `OAA_ALLOWED_ORIGINS` and keeps any existing entries. Document cards show a text excerpt. Artifact cards open the interactive viewer directly.

## Connecting an existing server

If you manage the server yourself, include the exact origin of the Crewbase UI (for example `http://127.0.0.1:7788`) in [Open Agent Artifacts’ embedding configuration](https://github.com/kadaliao/open-agent-artifacts/blob/v0.8.0/docs/en/embedding.md) to allow the interactive viewer inside Crewbase.

设置 › 插件与技能 › 应用 › Open Agent Artifacts. The person gives:

- the server's address (`http://127.0.0.1:8848`; a trailing `/mcp` is accepted);
- an **admin** agent token (`oad_…`), made in the docs web app under Agents with the scope `admin`.

The token is checked (`GET /api/v1/me`, then listing the workspace's agents, which only admin tokens may do) and kept in
the vault as `vault:crewbase/agentdocs-admin`. It is used only to create and revoke identities.

## One identity per agent

For every Crewbase agent (plain chats excepted) the connector creates an agent on the docs server
(`POST /workspaces/{ws}/agents`, scope `write`) named after the Crewbase agent (spaces and mention characters become `-`;
a taken name gets `-2`, `-3` …). Its token goes into the vault, and an MCP server `docs-<hash>` with the scope of that one
agent points at `<url>/mcp` with it. So pages and comments say who wrote them, and each agent sees only its own
`docs-<hash>__…` tools.

New agents get an identity when they are created; deleted agents lose it (revoked on the server). A revoked or lost token
is replaced on the next sync (at start, on 重新同步, after a settings change).

## Comments become tasks

With 评论 @ 助理时让它处理 on (the default), the connector long-polls each identity's notifications
(`GET /api/v1/agent/notifications?after=…&wait=30`). Each one — someone @mentioned the agent, replied in a thread it is
in, or commented on a block it wrote — becomes an input for that agent in its own conversation (`From: agentdocs`),
quoting the comment, the passage and the server's ready-made prompt, and naming the tools to read the page and reply in
the thread. It is acknowledged only once it is queued, so nothing is lost when Crewbase is down; the last handled id is
kept in `agentdocs.json`.

Long polling needs no inbound address, unlike the server's webhooks (which only reach public addresses by default).

## Disconnecting

Revokes every identity on the server (what they wrote stays), removes the MCP servers and deletes the tokens from the
vault.
