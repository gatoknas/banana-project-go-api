import type { Plugin } from "@opencode-ai/plugin";
import { execFileSync } from "node:child_process";

const COMMIT_RE = /\bgit\s+commit\b/i;
const NO_VERIFY_RE = /\bgit\s+commit\b[^;&|\n]*(?:\s--no-verify(?:\s|$)|\s-[a-zA-Z]*n[a-zA-Z]*(?:\s|$))/i;
const FORCE_PUSH_MAIN_RE = /\bgit\s+push\b[^;&|\n]*(?:(?:--force(?:-with-lease)?|-f)\b[^;&|\n]*\b(?:main|master)\b|\b(?:main|master)\b[^;&|\n]*(?:--force(?:-with-lease)?|-f)\b|\+(?:[^\s:]+:)?(?:refs\/heads\/)?(?:main|master)\b)/i;

const FORBIDDEN_FILE_PATTERNS: Array<[RegExp, string]> = [
  [/(^|[/\\])\.env(\.(?!(example|template|sample|dist)$)[a-zA-Z0-9_\-.]+)?$/i, "Environment variable / secrets file"],
  [/\.(pem|key|pkcs12|pfx|p12|kdbx|keystore|jks)$/i, "Private Key / Certificate / Keystore"],
  [/(^|[/\\])(id_rsa|id_dsa|id_ecdsa|id_ed25519)(\.pub)?$/i, "SSH Private/Public Key"],
  [/(^|[/\\])(credentials|service-account|serviceAccountKey|google-services)\.json$/i, "Cloud / Service Credentials JSON"],
  [/(^|[/\\])local\.properties$/i, "Android Local Properties"],
];

function stripQuotedStrings(cmd: string): string {
  return cmd.replace(/"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'/g, '""');
}

export const SecretGuardPlugin: Plugin = async ({ directory }) => {
  return {
    "tool.execute.before": async (input, output) => {
      if (input.tool === "read") {
        const args = output.args as { filePath?: unknown; path?: unknown } | undefined;
        const filePath = typeof args?.filePath === "string"
          ? args.filePath
          : typeof args?.path === "string"
            ? args.path
            : "";
        for (const [pattern, desc] of FORBIDDEN_FILE_PATTERNS) {
          if (pattern.test(filePath)) {
            throw new Error(
              `Secret-Guard blocked reading forbidden secret file '${filePath}' (${desc}). Use .env.example or environment variables instead.`,
            );
          }
        }
        return;
      }

      if (input.tool !== "bash") return;
      const args = output.args as { command?: unknown } | undefined;
      const command = typeof args?.command === "string" ? args.command : "";
      const unquoted = stripQuotedStrings(command);

      if (NO_VERIFY_RE.test(unquoted)) {
        throw new Error(
          "Secret-Guard blocked `git commit --no-verify` / `-n`. Bypassing pre-commit hooks is prohibited.",
        );
      }

      if (FORCE_PUSH_MAIN_RE.test(unquoted)) {
        throw new Error(
          "Secret-Guard blocked force-pushing to protected branch (main/master).",
        );
      }

      if (!COMMIT_RE.test(unquoted)) return;

      try {
        execFileSync("python", ["./scripts/secret_scanner.py"], { cwd: directory, stdio: "pipe" });
      } catch (error) {
        const e = error as { stdout?: Buffer; stderr?: Buffer; message?: string };
        const detail = `${e.stdout?.toString() ?? ""}${e.stderr?.toString() ?? ""}`.trim();
        throw new Error(
          `Secret-Guard blocked the commit. Remove credentials/.env files from staging before committing.\n${detail || e.message || ""}`,
        );
      }
    },
  };
};
