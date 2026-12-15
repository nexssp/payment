# Contributing to Nexss Payment

This repository is part of the Nexss Ecosystem. Keep the provider-neutral API small and composable; keep provider-specific API details inside provider adapters. Contributions should improve correctness, clarity, portability, or tested behavior without expanding the public API unnecessarily.

## Toolchain

Run repository checks through [Task](https://taskfile.dev) so local work and CI use the same targets. Install Task and Go, then list available targets with:

```sh
go install github.com/go-task/task/v3/cmd/task@latest
task
```

## Before opening a pull request

Run the complete gate:

```sh
task tidy
task fmt
task ci
```

Optional checks:

```sh
task vuln
task test:cover
```

For focused packages, use the corresponding Task target with `--`, for example `task test -- ./stripe/...`. Tests must use fake providers, injected Stripe backends, or `httptest`; do not use live payment credentials.

## Design requirements

- Public Go structs use exported field names directly and do not add JSON struct tags. NFlow schemas and external action payloads use snake_case; map them at the Flow adapter boundary and return snake_case result fields.
- Provider adapters should use Kernel `xerr` categories, preserve causes where useful, and avoid exposing credentials or raw provider response bodies.
- Mutating provider calls must use a stable application-generated idempotency key.
- Keep customer authorization, trusted pricing, persistence, webhook deduplication, reconciliation, and entitlements in the integrating application.
- Public interface changes need tests and a compatibility explanation. New dependencies need a clear reason and license review.

Thank you for contributing to Nexss Payment.
