# Changelog

## [v0.9.2] - 2026-12-16

Go caller attribution: a call site in your own module is no longer reported as <external> when an untrimmed binary runs outside its build directory (for example a multi-stage Docker build). The file is reported relative to your module root instead. The quickstart's new Running in Docker section explains how to set FRUGAL_REPO_ROOT to get paths relative to your repository root.

## [v0.9.1] - 2026-12-16

- Caller attribution walks past standard-library, dependency and vendored frames to your own code, so SDK calls made inside library hooks (an http.RoundTripper, middleware, callbacks) are attributed to your function. `<external>` is reported only when no frame of yours is found.
- The SDK reads its version at runtime from the module version you resolved.
- Docs: restructured README with a section on what data leaves your process, and a new SECURITY.md.

## [v0.9.0] - 2026-12-09

Initial public release of the Frugal SDK for Go: AI-call cost metrics (tokens, cache, reasoning, finish reason, service tier), prompt statistics and duplicate-request detection, exported over OpenTelemetry.

