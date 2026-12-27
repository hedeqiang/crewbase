# Artideck in Crewbase

`@crewbase/artideck` integrates [Artideck](https://github.com/Innei/artideck) natively into Crewbase while coexisting cleanly with `@crewbase/open-artifact`.

## What it provides
- **On-demand local runtime**: downloads `artideck` from npm into `<root>/apps/artideck/<version>` after verifying its published `sha512` integrity digest (requires Node.js `>= 20.12`).
- **Native Crewbase tools** (tool group `artideck`, separate from Open Artifact's `artifact` group):
  - `Artideck` (`start`, `get`, `check`, `list`, `changes`, `modules`, `tags`, `scene`, `canvas`, `publish`, `pull`, `report`, `storyboard`, `stop`)
  - `ArtideckComments` (`list`, `read`, `reply`, `resolve`, `add`, `ack`, `deliver`, `answer`, `note`, `choose`, `submit`, `pass`, `reject`, `waive`)
- **Embedded Preview & Library**: a local loopback reverse proxy rewrites Artideck's `frame-ancestors 'none'` CSP header to allow loopback origins so both **Settings › Artideck** and Crewbase's **Right Preview Panel** render Artideck live inside iframes.
- **Reopening work**: Crewbase keeps the viewer ID returned by `start` when `check` reports only validation results. When opening a saved card or preview, it looks up the current local server and proxy ports.
- **Live feedback delivery**: human comments, inline document answers, artboard round selections, and verify Pass/Reject verdicts are watched and automatically enqueued back into the owning Crewbase conversation.
- **Full Workflow (default ON, toggleable)**: installs Crewbase-adapted workflow skills (`artideck`, `artideck-brainstorming`, `artideck-executing-specs`, `artideck-verifying`, `artideck-design-system`, `artideck-interface-craft`, `artideck-using-git-worktrees`) and registers a dynamic session-start routing prompt fragment in `core/prompt`.
- **Coexistence with Open Artifact**: both plugins can be enabled simultaneously; `/artideck` uses `Artideck` tools and `/open-artifacts` uses `Artifact` tools without overriding each other.
