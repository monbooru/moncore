# moncore

Shared libraries for [monbooru](https://github.com/monbooru/monbooru) and its related apps, as a Go module: utility packages, and a framework for running an app with a web interface.

## Packages

Utility packages, independent of each other:

- `logx` - log levels on top of the standard library logger.
- `fsx` - atomic and durable file writes, atomic folder replacement, file name sanitizing.
- `desktop` - OS integration for Linux and Windows: per-OS paths, single instance, system tray, menu entry, start at login, disk and memory usage.
- `session` - in-memory browser sessions, session cookie, CSRF tokens, login gate and backoff, Host header check.
- `apitoken` - named bearer tokens with scopes, for `/api/v1`.
- `pairing` - pairing between two apps: the store of pending requests, the client, and the retry loop of the requesting side.
- `httpx` - JSON responses and errors, request parsing, file ETags.
- `markup` - parser and renderer for the bracket markup of notes and annotations, and a converter from HTML.
- `webui` - shared frontend files: htmx, fonts, `base.css`, `base.js` and the `webui/*` templates. The static files are served at `/static/shared/`.
- `theme` - theme listing, validation, installation of bundled themes, and serving.

App framework, built on the packages above:

- `app` - entry point of an app: command line, startup, log file and tray on desktop, health check, shutdown and restart.
- `app/config` - TOML settings file with environment variable overrides. Saving keeps values edited in the file while the app runs.
- `app/shell` - web server and page layout: routing, middleware, login, API tokens, first-run setup, settings page, themes and templates. Its static files are served at `/static/shell/`.
- `app/link` - pairing routes and settings, connection status in the footer, and the HTTP clients used to call a paired app.

## License

[AGPL-3.0](LICENSE).
