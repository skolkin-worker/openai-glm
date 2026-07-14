# Contributing

Thanks for your interest in improving **openai-glm**! This is a small,
stdlib-only Go project — contributions of all sizes are welcome.

## Development setup

```bash
git clone https://github.com/skolkin-worker/openai-glm.git
cd openai-glm
go test ./...
go run .
```

Requires Go 1.21+.

## Before opening a pull request

1. **Format & vet:**
   ```bash
   gofmt -w .
   go vet ./...
   ```
2. **Tests:** add or update tests for any behaviour you change. The project
   targets ≥ 80% statement coverage.
   ```bash
   go test -cover ./...
   ```
3. **No new dependencies.** This project deliberately uses only the Go
   standard library. If you think an external dependency is unavoidable,
   open an issue to discuss it first.
4. **Keep commits focused** and write clear messages (the repo uses
   [Conventional Commits](https://www.conventionalcommits.org/), e.g.
   `feat:`, `fix:`, `docs:`, `test:`, `refactor:`).

## Code style

- Match the style of the surrounding code.
- Keep handlers thin; put reusable logic in named helpers.
- Exported behaviour should be covered by a test in a `*_test.go` file.

## Reporting bugs

Open an issue with:
- the `openai-glm` version (or commit),
- the relevant config (env vars, redacting secrets),
- the request and the response (or error) you got,
- what you expected instead.

## Licensing

By contributing you agree that your changes will be licensed under the
project's [MIT license](./LICENSE).
