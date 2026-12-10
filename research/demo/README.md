# Standalone browser demonstration

**Lenovo Codex container** — from the research worktree root with Go 1.27.4

```sh
go run ./research/demo/cmd/bundle
```

Open `bin/logfalcon-demo.html` locally. The source `index.html` is a
template for the builder. The generated file is self-contained and can be
copied to a Mac without moving the repository. It requires JavaScript,
WebAssembly and the browser's gzip DecompressionStream support. A phone
file-preview app may disable scripts.

The Go builder compiles the local WebAssembly command, compresses it and
inlines it with the matching Go JavaScript runtime, logo, stylesheet, app and
license notices. It writes to an ignored build directory. The page has a
restrictive content policy and makes no API calls. Downloads are generated
from synthetic bytes and enabled only for structurally ended examples.

The controls run six fixed, independent scenarios. Open the recording rows
to see byte offsets, sample counts and evidence. Expand **Could LogFalcon
read fewer bytes?** to see the conditional savings. The page makes no
controller throughput or real flight-duration claim.

## Browser verification

The optional browser test uses an existing Playwright Core installation and
its headless Chromium browser. These are development tools only. The build
and the HTML do not require Node or Playwright. It writes screenshots and
synthetic downloads under `bin/`.

**Lenovo Codex container** — when Playwright Core is available to Node

```sh
node research/demo/browser.test.cjs
```

The test loads the generated file with networking disabled at 1280, 390 and
320 CSS pixels. It checks all scenarios, rapid switching during animation,
retry, download availability, file lengths, layout overflow and browser errors.
The smaller viewports emulate phone sizes. Safari and real devices remain
untested. This checkout has no deployment configuration for the demo.
