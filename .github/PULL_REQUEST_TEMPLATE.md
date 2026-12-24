## Summary

## Tests run

- [ ] `go test ./...`
- [ ] `go test -race ./...` (for concurrency changes)
- [ ] `go test -tags=integration ./...` with `TEST_DATABASE_URL` (for store/API changes)
- [ ] `cd web && pnpm typecheck && pnpm build` (for web changes)

## Notes

- [ ] I did not commit real tokens, keys, or customer data.
- [ ] I wrote this change myself or verified every generated line; I can explain the behavior.
- [ ] Docs/contracts updated if behavior changed (`api/openapi.yaml`, `docs/`).
