# 🔐 Self-Hosted Authentik OIDC IdP (`auth.ayurami.com`)

Deployment manifests, Authentik Blueprints, Caddy TLS configuration, and operator runbook for the **Banana Project / Ayurami** Identity Provider on the Hostinger KVM 2 VPS.

---

## 1. Architecture & Security Posture

- **Image:** `ghcr.io/goauthentik/server:2025.10` (`server` + `worker`, MIT open-source core, **PostgreSQL-only — no Redis**).
- **Database Isolation:** Dedicated `postgres:16-alpine` container (`authentik-postgres`) so Authentik's session/task connection pool never competes with `banana_project_db`.
- **Zero-Trust Binding:** `authentik-server` listens strictly on `127.0.0.1:9000`. Public HTTPS traffic terminates at **Caddy (`:443`)** for `https://auth.ayurami.com`.
- **Least Privilege:** `authentik-worker` does **not** mount `/var/run/docker.sock` (not needed for embedded OIDC providers).
- **Zero Secrets in Git:** Real passwords, `AUTHENTIK_SECRET_KEY`, and SMTP credentials live only in `.env` on the VPS (`chmod 600 .env`).

---

## 2. Prerequisites (DNS & Transactional SMTP)

### 2.1 DNS Record (`auth.ayurami.com`)
In your `ayurami.com` DNS provider, add:
- **A record:** `auth` → `<VPS_IPV4>`
- **AAAA record (optional):** `auth` → `<VPS_IPV6>`

Wait until `dig +short auth.ayurami.com` resolves to your VPS IP before reloading Caddy.

### 2.2 Transactional SMTP Relay (Brevo or Resend)
VPS providers generally block port 25 and lack email reputation. Use a free-tier transactional SMTP provider so password-recovery emails land in inboxes:
- **Brevo:** Verify `ayurami.com` (add SPF + DKIM TXT records), then create an SMTP key (`smtp-relay.brevo.com:587`, TLS).
- **Resend:** Verify `ayurami.com` (SPF + DKIM + DMARC), create an API key (`smtp.resend.com:587`, username `resend`, TLS).

---

## 3. VPS Deployment Steps (Podman + Caddy)

```bash
# 1. Copy deploy/authentik/ to the VPS (e.g. /opt/ayurami/authentik)
mkdir -p /opt/ayurami/authentik/custom-templates
cd /opt/ayurami/authentik

# 2. Create .env from template and lock permissions
cp .env.example .env
chmod 600 .env

# 3. Generate strong secrets and populate .env (PG_PASS, AUTHENTIK_SECRET_KEY, SMTP creds)
openssl rand -base64 36
openssl rand -base64 60
nano .env

# 4. Launch the Podman stack
podman compose -f podman-compose.yml up -d

# 5. Verify containers are healthy (server listens on 127.0.0.1:9000)
podman ps
curl -sSf http://127.0.0.1:9000/-/health/live/
```

### 3.1 Enable HTTPS via Caddy
Append [`Caddyfile.authentik`](./Caddyfile.authentik) into `/etc/caddy/Caddyfile`, validate, and reload:

```bash
sudo caddy validate --config /etc/caddy/Caddyfile
sudo systemctl reload caddy
```

---

## 4. Initial Bootstrap & Security Flows

1. **Create initial superuser (`akadmin`):**
   Open `https://auth.ayurami.com/if/flow/initial-setup/` immediately after startup and set a strong password + **TOTP MFA** for `akadmin`.
2. **Verify Blueprint auto-application:**
   In **Admin Interface → Customization → Blueprints**, confirm **`Ayurami Banana Project IAM Blueprint`** (`custom/ayurami-iam.yaml`) has status **`Enabled`** and **`Successful`**. This automatically provisions:
   - Password Policy: `ayurami-strong-password-policy` (min 12 chars, upper/lower/digit, zxcvbn >= 2, HIBP check)
   - Groups: `ayurami-admin`, `ayurami-salesperson`
   - 4 Public PKCE OIDC Applications:
     - `ayurami-web` (`https://admin.ayurami.com/auth/callback`, `http://localhost:8081/auth/callback`)
     - `ayurami-mobile-pos` (`com.ayurami.pos://auth/callback`)
     - `ayurami-receipt-scanner` (`http://127.0.0.1:8095/auth/callback`)
     - `ayurami-bruno` (`http://127.0.0.1:8080/auth/callback`, `https://oauth.usebruno.com/callback`)
3. **Wire Strong Password Policy & Self-Service Password Recovery:**
   - **Admin → Flows & Stages → Flows → `default-recovery-flow`** (or create `ayurami-recovery-flow`):
     1. Identification stage (`username` or `email`)
     2. Email stage (uses global SMTP config from `.env`)
     3. Prompt stage (new password) — **bind `ayurami-strong-password-policy`** as a validation policy
     4. User Write stage (updates password)
     5. User Login stage
   - Attach this recovery flow to **`default-authentication-flow` → Identification Stage → Recovery flow**, so the login screen shows **"¿Olvidaste tu contraseña?"**.
   - **Account Lockout:** Under **Customization → Policies**, create a `ReputationPolicy` (e.g., threshold `-5`) and bind it to `default-authentication-flow` to rate-limit brute-force attempts.
   - **MFA / Passkeys:** In `default-authentication-flow`, enable Authenticator Validation (`TOTP`, `WebAuthn/Passkeys`) — required for `ayurami-admin`, optional/recommended for `ayurami-salesperson`.
4. **Test Outbound SMTP Email:**
   ```bash
   podman exec -it authentik-worker ak test_email admin@ayurami.com
   ```
5. **Provision Initial Staff Accounts:**
   Under **Directory → Users**, create each Ayurami staff member with:
   - `username` matching their existing lowercase `users.username` in `banana_project_db` (enables seamless one-time account linking in Phase 2)
   - Valid `email` (required for password recovery)
   - `name` (full name)
   - Group membership: `ayurami-admin` or `ayurami-salesperson`

---

## 5. Verification Checklist

- [ ] `curl -s https://auth.ayurami.com/application/o/ayurami-web/.well-known/openid-configuration | jq .issuer` returns `https://auth.ayurami.com/application/o/ayurami-web/`.
- [ ] `curl -s https://auth.ayurami.com/application/o/ayurami-web/jwks/ | jq .keys[0].kid` returns a valid RSA/EC signing key.
- [ ] Weak password (e.g., `12345678`) is rejected by `ayurami-strong-password-policy`.
- [ ] Self-service "Forgot password" delivers a valid reset email via Brevo/Resend SMTP.
- [ ] Issued ID/Access token contains `sub` (UUID), `preferred_username`, `email`, `name`, and `groups` (`["ayurami-admin"]` or `["ayurami-salesperson"]`).

---

## 6. Backups & Operations

Include both the PostgreSQL dump and media volume in your VPS backup schedule:

```bash
# Logical backup of authentik_db
podman exec authentik-postgres pg_dump -U authentik authentik > /var/backups/authentik_$(date +%F).sql

# Inspect logs
podman logs -f authentik-server
podman logs -f authentik-worker
```
