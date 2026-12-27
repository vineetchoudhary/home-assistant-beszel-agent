# Contributing

## Report a problem

Search [app issues](https://github.com/vineetchoudhary/home-assistant-beszel-agent/issues) or [upstream Beszel issues](https://github.com/henrygd/beszel/issues) first. Then open a [bug report or feature request](https://github.com/vineetchoudhary/home-assistant-beszel-agent/issues/new/choose). The bug form asks for the app, versions, reproduction steps and redacted logs. Report vulnerabilities through the [security process](SECURITY.md).

## Submit changes

- Match the existing code style and update affected documentation.
- Keep READMEs focused on purpose and quick setup. Link to detailed guides for advanced topics.
- Each app's `DOCS.md` appears inside Home Assistant. Keep setup and requirements self-contained. Link every advanced option to a focused reference with defaults and useful examples.
- Keep each Markdown paragraph and list item on one physical line without wrapping sentences. Do not use em dashes or semicolons.
- To see the documentation site while writing, run `docker run --rm -it -p 8000:8000 -v "$PWD:/docs" squidfunk/mkdocs-material:9.8.3` and open `http://localhost:8000/`. A new page also needs an entry in `mkdocs.yml` and `docs/pages.py`.
- Run `./scripts/test-all.py --quick` while working and the relevant [tests](TESTING.md) before submitting. Verify changed app behavior in Home Assistant.

For development details, see [architecture](ARCHITECTURE.md), [HA OS acceptance checks](MANUAL_CHECKLIST.md) and [publishing](RELEASE.md).
