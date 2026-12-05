# Superman test studio

This note records the first implementation slice of the mobile test workspace.

## Implemented

- The product/module identity is `Superman` and the Go module is
  `github.com/saturn-ai-666/saturn-superman`.
- The desktop sidebar has a Test studio page.
- The page can add an application source directory and stores a lightweight
  source index.
- The page can import SpecX-shaped JSON/YAML, Markdown step files, and the
  18-column mobile test case workbook format used by the supplied Excel file.
- Imported cases are validated, merged by `case_id`, and persisted under the
  user's Superman config directory.
- Starting a test creates the durable run manifest and, when the prerequisites
  are present, launches the Skill's formal Android foreground queue. The
  adapter calls `prepare-platform-cases.py`, `run-state.py init`,
  `active-run.py register`, and `foreground-queue-runner.py`; the Skill then
  owns leases, checkpoints, evidence delivery, Excel backfill and finalization.
- On Windows the adapter supplies a local `fcntl` compatibility module for
  the Skill's advisory locks. A real SpecX session ID is still required via
  `SUPERMAN_SPECX_SESSION_ID` (or an equivalent supported session variable);
  Superman never fabricates one.
- The supplied Skill's continuous runner is Android-only at present. iOS is
  retained in the case model and source scan, but Superman reports that an iOS
  execution adapter is unavailable instead of silently claiming execution.
- HTTP/HTTPS response assertions support the JSONPath subset used by the case
  contract, expected JSON types, formatting transforms, and API-to-screen
  equality/containment checks.
- WebSocket text/JSON frame assertions are represented in the same evidence
  model and report undecryptable traffic separately from a business failure.

## Supplied-material verification

The supplied workbook was imported successfully with 123 executable cases and
no import warnings. The supplied source archive was indexed successfully with
353 source files.

## Runtime prerequisites

The desktop build needs Python, the installed Skill directory, the Codex CLI,
ADB and an Appium endpoint. Override discovery when needed with
`SUPERMAN_SPECX_SKILL_ROOT`, `SUPERMAN_SPECX_PYTHON`,
`SUPERMAN_SPECX_CODEX_COMMAND`, `SUPERMAN_SPECX_ADB` and
`SUPERMAN_SPECX_APPIUM_URL`.

For an `.xlsx` source, the adapter also emits the Skill's `source-index.json`
and `backfill-manifest.json`, so the formal runner can write and verify the
Android executor, result and screenshot in the originating workbook.
