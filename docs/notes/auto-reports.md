# Automatic task reports

When a gateway has a data directory, every `phone_release` writes a self-contained HTML report and matching JSON data file to the phone's files folder. The report reuses the existing task history evidence: inline screenshots, step status, tool arguments, screen text, intents, and approvals. `phone_release { export: true }` keeps its existing recording approval flow and adds the recording when allowed.

The built-in agent identifies tests and submits structured findings at completion. Test tasks render a result table with observed and expected behavior and, for API checks, the captured endpoint, response status and selected scalar response values. Missing evidence or uncertain mappings are unverified. The summary is plain text; reports do not render model-supplied HTML.

An API field must cite a request read in the same task through approved `phone_traffic` with `bodies: true`. The exporter keeps only the selected, redacted JSON scalar, not full bodies or headers. Findings are stored with the task so Activity can re-export them even after the capture ends. Old tasks without structured findings retain their steps and screenshots but cannot recover unrecorded API comparisons. The result card offers Open HTML report when the file was saved, and Activity opens the exported HTML in a browser (Safari on macOS).
