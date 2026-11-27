# Git workflow

The user authorizes committing and pushing project changes to `origin`
(`https://github.com/42dmitriy/tmon-go.git`) during development.

- Commit and push after each coherent, verified feature, fix, or documentation milestone.
- During longer active work, aim for a verified intermediate checkpoint approximately every 30 minutes. Complete a coherent change before pushing; do not publish unfinished changes just to satisfy the interval.
- Inspect the staged diff and run checks appropriate to the change. For Go behavior changes, use `go test ./...` and `go vet ./...`. Real-service and browser acceptance tests are opt-in; do not run them as part of an ordinary push.
- Use the real user's Git identity, not the sandbox account's automatic identity. Prefer configured Git identity; when unavailable, use the identity resolved by Git in the user's normal session.
- Keep `.env`, private configuration, authentication cookies, databases, browser profiles, SDKs, binaries, downloaded `.torrent` files and local acceptance artifacts out of Git. Only publish sanitized configuration examples.
- Before pushing, check the remote branch and preserve any existing remote work. Never force-push or overwrite unrelated user changes.
- Avoid empty commits and pushes when nothing changed. This cadence applies while working on the project; it does not require an unattended scheduled task.
- Keep the roadmap and deployment documentation consistent with verified behavior. Report the pushed branch and commit when a milestone is published.
