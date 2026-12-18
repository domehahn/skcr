# Changelog

## Unreleased

### Added

- `skcr compile --target skeval --spec-author <identity>`: compiles a split v2
  source skill (descriptor/contract/Eval v2) into a canonical `skeval.spec/v1`
  evaluation specification (`spec.json`) together with the reviewed
  `contract.yaml` and `evals/`, a `pinned-spec.json` with the
  `spec_digest`/`suite_digest` pair for skgate `policy.evaluation.pinned_specs`,
  a build manifest and checksums. The spec is validated with skeval's own
  loader (`github.com/domehahn/skeval/pkg/spec`) and its digests are computed
  exactly as skeval/skgate compute them. Ambiguous or unsafe sources
  (unmapped attack categories, placeholder or script content, control
  characters, oversized inputs, non-independent spec author, limits skeval
  cannot express) are refused. See `docs/EVAL_SPEC.md`.

### Changed

- Go 1.25 is now required (`go 1.25.0` in `go.mod`), because skcr imports
  `github.com/domehahn/skeval` (main pseudo-version
  `v0.0.0-20261218120605-028689a27e16`). CI follows `go.mod`.
- The determinism CI gate also runs the skeval golden and determinism tests.
