#!/usr/bin/env python3
import unittest
import json
import io
import sys
from unittest.mock import patch

# Import the scanner
sys.path.insert(0, ".")
from scripts import secret_scanner


class TestSecretScanner(unittest.TestCase):

    def _run_hook(self, payload):
        captured_stdout = io.StringIO()
        with patch("sys.stdin", io.StringIO(json.dumps(payload))), \
             patch("sys.stdout", captured_stdout):
            secret_scanner.run_as_lifecycle_hook()
        return json.loads(captured_stdout.getvalue())

    def test_forbidden_filename_patterns(self):
        forbidden_samples = [
            ".env",
            ".env.local",
            ".env.production",
            ".env.staging",
            "server/.env",
            "config/id_rsa",
            "keys/server.key",
            "keys/cert.pem",
            "auth/credentials.json",
            "android/local.properties",
            "config/serviceAccountKey.json",
        ]
        for fname in forbidden_samples:
            self.assertIsNotNone(
                secret_scanner.match_forbidden_file(fname),
                f"Expected {fname} to be flagged as forbidden",
            )

    def test_allowed_filename_patterns(self):
        allowed_samples = [
            ".env.example",
            ".env.template",
            ".env.sample",
            ".env.dist",
            "server/.env.example",
            "src/utils/crypto.go",
            "README.md",
            "package.json",
        ]
        for fname in allowed_samples:
            self.assertIsNone(
                secret_scanner.match_forbidden_file(fname),
                f"Expected {fname} to be allowed, but it was flagged",
            )

    def test_secret_content_patterns(self):
        sensitive_lines = [
            "-----BEGIN " + "RSA PRIVATE KEY-----",
            "AKIA" + "IOSFODNN7EXAMPLE",
            "ghp_" + "1234567890abcdefghijklmnopqrstuvwxyzAB",
            "AIza" + "SyD-1234567890abcdefghijklmnopqr",
            "postgres://" + "admin:SuperSecretPass123!@db.banana.internal:5432/main",
            "mongodb+srv://" + "root:MyP@ssw0rd99@cluster0.abcde.mongodb.net/test",
            "xoxb-" + "123456789012-1234567890123-abcdefghijklmnopqrstuvwx",
            "sk_live_" + "51Abcdefghijklmnopqrstuvwx1234567890",
            'api_key = "' + "a1b2c3d4e5f6g7h8i9j0k1l2m3n4o5p6" + '"',
        ]
        for line in sensitive_lines:
            matched = False
            for pattern, _ in secret_scanner.SECRET_PATTERNS:
                if pattern.search(line):
                    matched = True
                    break
            self.assertTrue(matched, f"Expected content line to be flagged: {line}")

    def test_safe_placeholder_lines(self):
        safe_lines = [
            'API_KEY="your_api_key_here"',
            'DB_PASS="<password>"',
            'SECRET_TOKEN="placeholder"',
            'token = os.Getenv("SECRET_KEY")',
            'const secret = process.env.API_KEY',
            'postgres://user:password@localhost:5432/db',
        ]
        for line in safe_lines:
            self.assertTrue(secret_scanner.is_safe_line(line), f"Expected line to be recognized as safe: {line}")

    def test_lifecycle_hook_blocks_git_commit_when_secrets_found(self):
        mock_payload = {
            "toolCall": {
                "name": "run_command",
                "args": {
                    "CommandLine": "git commit -m 'feat: add config'",
                    "Cwd": "."
                }
            }
        }
        with patch("scripts.secret_scanner.scan_staged_files", return_value=(["Forbidden file staged: .env"], [])):
            output = self._run_hook(mock_payload)
            self.assertEqual(output.get("decision"), "deny")
            self.assertIn("Forbidden file staged", output.get("reason", ""))

    def test_lifecycle_hook_uses_payload_cwd_when_tool_arg_omitted(self):
        mock_payload = {
            "cwd": "/workspace/banana-project-go-api",
            "toolCall": {
                "name": "run_command",
                "args": {
                    "CommandLine": "git commit -m 'feat: add config'"
                }
            }
        }
        with patch("scripts.secret_scanner.scan_staged_files", return_value=([], [])) as mock_scan:
            output = self._run_hook(mock_payload)
            self.assertEqual(output.get("decision"), "allow")
            mock_scan.assert_called_once_with("/workspace/banana-project-go-api")

    def test_lifecycle_hook_allows_git_commit_when_clean(self):
        mock_payload = {
            "toolCall": {
                "name": "run_command",
                "args": {
                    "CommandLine": "git commit -m 'feat: add config'",
                    "Cwd": "."
                }
            }
        }
        with patch("scripts.secret_scanner.scan_staged_files", return_value=([], [])):
            output = self._run_hook(mock_payload)
            self.assertEqual(output.get("decision"), "allow")

    def test_lifecycle_hook_blocks_git_commit_no_verify(self):
        cases = [
            "git commit --no-verify -m 'wip'",
            "git commit -n -m 'wip'",
            "git commit -an -m 'wip'",
            "git add . && git commit --no-verify -m 'wip'",
        ]
        for cmd in cases:
            payload = {
                "toolCall": {"name": "run_command", "args": {"CommandLine": cmd}}
            }
            output = self._run_hook(payload)
            self.assertEqual(output.get("decision"), "deny", f"Expected deny for: {cmd}")
            self.assertIn("pre-commit hooks", output.get("reason", ""))

    def test_lifecycle_hook_allows_no_verify_inside_commit_message(self):
        payload = {
            "toolCall": {
                "name": "run_command",
                "args": {"CommandLine": 'git commit -m "block --no-verify and -n flags"'}
            }
        }
        with patch("scripts.secret_scanner.scan_staged_files", return_value=([], [])):
            output = self._run_hook(payload)
            self.assertEqual(output.get("decision"), "allow")

    def test_lifecycle_hook_blocks_force_push_to_protected_branch(self):
        blocked = [
            "git push --force origin main",
            "git push -f origin main",
            "git push origin main --force",
            "git push --force-with-lease origin master",
            "git push origin +main",
            "git push origin +HEAD:main",
        ]
        for cmd in blocked:
            payload = {
                "toolCall": {"name": "run_command", "args": {"CommandLine": cmd}}
            }
            output = self._run_hook(payload)
            self.assertEqual(output.get("decision"), "deny", f"Expected deny for: {cmd}")

        allowed = [
            "git push -u origin 77-optimize-agents",
            "git push --force-with-lease origin 77-optimize-agents",
            "git push origin main",
        ]
        for cmd in allowed:
            payload = {
                "toolCall": {"name": "run_command", "args": {"CommandLine": cmd}}
            }
            output = self._run_hook(payload)
            self.assertEqual(output.get("decision"), "allow", f"Expected allow for: {cmd}")

    def test_lifecycle_hook_blocks_reading_forbidden_secret_files(self):
        for tool_name, arg_key in [("read_file", "Path"), ("view_file", "AbsolutePath")]:
            for path in [".env", "/repo/.env.production", "/repo/keys/server.key", "/repo/credentials.json"]:
                payload = {"toolCall": {"name": tool_name, "args": {arg_key: path}}}
                output = self._run_hook(payload)
                self.assertEqual(output.get("decision"), "deny", f"Expected deny for {tool_name}({path})")

            for safe_path in [".env.example", "/repo/.env.template", "/repo/internal/handlers/category.go"]:
                payload = {"toolCall": {"name": tool_name, "args": {arg_key: safe_path}}}
                output = self._run_hook(payload)
                self.assertEqual(output.get("decision"), "allow", f"Expected allow for {tool_name}({safe_path})")

    def test_lifecycle_hook_allows_non_commit_tools(self):
        mock_payload = {
            "toolCall": {
                "name": "run_command",
                "args": {
                    "CommandLine": "go test ./...",
                    "Cwd": "."
                }
            }
        }
        output = self._run_hook(mock_payload)
        self.assertEqual(output.get("decision"), "allow")


if __name__ == "__main__":
    unittest.main()
