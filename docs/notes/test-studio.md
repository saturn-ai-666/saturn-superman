# Superman test studio

This note records the first implementation slice of the mobile test workspace.

## Implemented

- The product/module identity is `Superman` and the Go module is
  `github.com/saturn-ai-666/saturn-superman`.
- The desktop sidebar has a Test studio page.
- The page can add an application source directory and stores a lightweight
  source index.
- The application source directory is optional for execution. With only
  imported cases and an idle real phone, Test Studio runs a black-box queue;
  source code adds static analysis, locator hints, API mapping and source-line
  correlation but is not required for device actions or screenshots.
- The page can import SpecX-shaped JSON/YAML, Markdown step files, and the
  18-column mobile test case workbook format used by the supplied Excel file.
- Imported cases are validated, merged by `case_id`, and persisted under the
  user's Superman config directory.
- Starting a test creates the durable run manifest and launches the Skill's
  formal queue for each available platform. When the desktop app has its
  built-in Pilot, Superman executes each case through its own configured model
  and real-phone tools; Codex/Claude CLI is not required. The adapter still
  calls the Skill's `prepare-platform-cases.py`, `run-state.py`,
  `active-run.py`, delivery, backfill and finalization commands, so the Skill
  continues to own leases, checkpoints, evidence delivery, Excel backfill and
  finalization.
- On Windows the adapter supplies a local `fcntl` compatibility module for
  the Skill's advisory locks. The built-in Agent binds each run to a Superman
  internal session ID, not to Codex or another CLI session. The external
  fallback adapter still accepts `SUPERMAN_SPECX_SESSION_ID` (or an
  equivalent supported session variable).
- iOS now has a Superman-owned WDA/Appium executor and foreground queue
  adapter. It reuses the Skill's run-state, active-run registry, lease,
  checkpoint, evidence delivery, backfill and finalization commands while
  replacing only the Android ADB/UiAutomator2 action layer.
- HTTP/HTTPS response assertions support the JSONPath subset used by the case
  contract, expected JSON types, formatting transforms, and API-to-screen
  equality/containment checks.
- WebSocket text/JSON frame assertions are represented in the same evidence
  model and report undecryptable traffic separately from a business failure.
- The Test Studio run view now shows the selected phone's live mirror, the
  current built-in Agent steps, and a redacted live HTTP/HTTPS capture panel.
  Each built-in case emits start/finish events and records its screenshot and
  page-source evidence paths in the run view.
- The Test Studio now has four working tabs: explicit HTTP/HTTPS interface
  checks, UI automation/real-device execution, API-to-screen data comparison,
  and HTML/Excel report export. The comparison tab refreshes the same
  structured screen elements used by `phone_observe` and matches them with
  captured response JSONPath values. WebSocket handshakes, messages and
  bounded frames remain in the live traffic panel.
- The selected phone's right panel keeps the **打开 HTTP 面板** switch. When
  it is closed, the unused space shows a live control-tree inspector; when it
  is open, the existing HTTP/HTTPS and WebSocket traffic view remains in
  place. The panel can start local automatic capture, choose a request and a
  screen element, and save a reusable interface/UI field mapping.
- Field mappings store the request matcher, response JSONPath, UI locator,
  extraction mode, transform hint and assertion rule, but never a fixed
  runtime value. They can be created without an AI connection. A local
  heuristic can suggest a JSONPath from the selected response and UI label;
  any future AI suggestion remains optional and still requires human
  confirmation.

## Framework and open-source alignment

Superman's current UI automation engine is its own Go gateway and phone
drivers. Android observations come from the Companion/accessibility tree and
the Android driver; iOS observations come from CoreDevice/RemoteXPC or the
WebDriverAgent helper where the platform requires it. The normalized
`internal/screen.Screen` and `screen.Element` model is the locator layer used
by the agent and the data-comparison tab. This is not Robot Framework, Poco,
or image-only automation.

The open-source projects are integration points rather than replacements for
the phone gateway:

| Project | Superman use |
| --- | --- |
| [Appium Inspector](https://github.com/appium/appium-inspector) | Optional locator/debug companion when a platform tree needs inspection. |
| [Robot Framework AppiumLibrary](https://docs.robotframework.org/docs/different_libraries/appium) | Future import/export adapter for keyword cases; it should call Superman's device/session contract rather than create a second device manager. |
| [mitmproxy](https://docs.mitmproxy.org/stable/) | Reference compatibility target for HTTP/HTTPS/WebSocket flow semantics. Superman's native Go proxy remains the default to preserve approvals and bounded evidence. |
| [Airtest/Poco](https://airtest.doc.io.netease.com/en/) | Optional fallback for image/OCR or custom-rendered screens that have no reliable accessibility identifiers. |
| [Maestro](https://docs.maestro.dev/) | Optional YAML import/export format for simple black-box UI flows; execution still goes through the Superman queue so screenshots and network evidence stay unified. |

The four tabs are therefore useful for both test development and test-team
execution: source code is optional, while a real phone, an imported case and
the required app/test environment are still needed for a real result. A
direct interface check is not passive app traffic capture; the latter must be
enabled in the phone's interface-monitor switch.

## Supplied-material verification

The supplied workbook was imported successfully with 123 executable cases and
no import warnings. The supplied source archive was indexed successfully with
353 source files.

## Runtime prerequisites

The desktop build needs Python and the installed Skill directory for the formal
queue, plus the configured Superman model and a connected real phone for the
built-in Agent. Android and iOS use Superman's existing phone drivers; Codex
CLI is only an optional external fallback. Override discovery when needed with
`SUPERMAN_SPECX_SKILL_ROOT`, `SUPERMAN_SPECX_PYTHON`,
`SUPERMAN_SPECX_CODEX_COMMAND`, `SUPERMAN_SPECX_ADB` and
`SUPERMAN_SPECX_APPIUM_URL`, `SUPERMAN_SPECX_WDA_URL`,
`SUPERMAN_SPECX_IOS_UDID` and `SUPERMAN_SPECX_IOS_BUNDLE_ID`.

For an `.xlsx` source, the adapter also emits the Skill's `source-index.json`
and `backfill-manifest.json`, so the formal runner can write and verify the
Android executor, result and screenshot in the originating workbook.
