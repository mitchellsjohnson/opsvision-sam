# OpsVision

OpsVision is an open-source, multi-tenant operational metrics program app. It
provides a versioned metric framework, a monthly close process, dashboards, and
an AI guide named SAM, a wise owl who helps teams understand their numbers.

## Stack

- Frontend: React (`web/`)
- Backend: Go on AWS (`api/`)
- Auth: Auth0
- AI: Ask SAM calls the Anthropic Messages API (Claude) at
  `https://api.anthropic.com`, or at the base URL set in
  `OPSVISION_ASSISTANT_BASE_URL`. Each member saves their own Claude API key,
  which is stored encrypted with AWS KMS, or with AES-256-GCM in local
  development. A tenant admin selects the model. See
  [the environment reference](docs/deploy/environment.md#assistant).

## Status

Early development. Interfaces and data models will change.

## Documentation

- [Design spec](docs/superpowers/specs/2026-10-30-opsvision-design.md)

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Report security issues as described in
[SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE)
