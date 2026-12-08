# OpsVision

OpsVision is an open-source, multi-tenant operational metrics program app. It
provides a versioned metric framework, a monthly close process, dashboards, and
an AI guide named SAM, a wise owl who helps teams understand their numbers.

## Stack

- Frontend: React (`web/`)
- Backend: Go on AWS (`api/`)
- Auth: Auth0
- AI: Ask SAM calls the Anthropic Messages API for Claude. Requests go to
  `https://api.anthropic.com` unless `OPSVISION_ASSISTANT_BASE_URL` sets another
  base URL. Each member saves their own Claude API key. The API encrypts each
  key with AWS KMS when `OPSVISION_CREDENTIAL_KMS_KEY_ID` is set. Otherwise it
  uses AES-256-GCM with the local key in `OPSVISION_CREDENTIAL_KEY` (base64 of
  32 bytes). With neither set, saving a key answers 503 `assistant_unavailable`
  and Ask SAM is unavailable. A tenant admin selects the model. The
  [assistant variables](docs/deploy/environment.md#assistant) list the settings.

## Status

Early development. Interfaces and data models will change.

## Documentation

- [Design spec](docs/superpowers/specs/2026-10-30-opsvision-design.md)

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Report security issues as described in
[SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE)
