# Automatic task reports

When a gateway has a data directory, every `phone_release` writes a self-contained HTML report and matching JSON data file to the phone's files folder. The report reuses the existing task history evidence: inline screenshots, step status, tool arguments, screen text, intents, and approvals. `phone_release { export: true }` keeps its existing recording approval flow and adds the recording when allowed.

Network request and response bodies are not added to ordinary UI reports. A task that explicitly reads network traffic still records its redacted traffic-read step metadata; full traffic evidence remains in the existing traffic/Test Studio export path, with the existing credential-redaction rules.
