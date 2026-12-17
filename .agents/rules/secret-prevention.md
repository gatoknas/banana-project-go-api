---
trigger: always_on
description: Prevent hardcoded credentials, .env files, and private keys from ever being committed or exposed.
---

# Sensitive Data & Secret Prevention

- **Zero hardcoded credentials:** Never embed real API keys, tokens, passwords, or private keys in code, tests, issues, or PRs. Use environment variables (`os.Getenv(...)`) or external secret stores.
- **Environment files:** Keep real `.env*` files git-ignored; commit only `.env.example` templates with placeholders.
- **Deterministic enforcement:** Secret scanning runs via `scripts/secret_scanner.py` in pre-commit (`lefthook`) and agent `PreToolUse` hooks/plugins. If blocked, unstage with `git restore --staged <file>` and remove the secret.
