# 🏗️ Banana Project — Isometric Workspace Architecture (FossFLOW)

Interactive **3D / 2.5D isometric software architecture studio** for the entire **Banana Project / Ayurami** workspace (`banana-project-web`, `banana-project-mobile`, `banana-project-go-api`, `banana-project-bruno-collection`, PostgreSQL 16, Google Sheets / Gmail receipt sync, Podman, Caddy, and Grafana / Loki).

Powered by **[FossFLOW](https://github.com/victortassinari/FossFLOW)** (`docker.io/stnsmith/fossflow:latest`), running locally on **Podman** at **`http://localhost:8090`** with persistent server-side JSON storage mounted directly to [`./diagrams/`](./diagrams/).

---

## 🚀 Quick Start (Podman on `:8090`)

Port **`8090`** is reserved for the architecture studio so it never collides with Web (`:8081`), Go API (`:8082`), Grafana (`:3000`), Loki (`:3100`), pgAdmin (`:5050`), or PostgreSQL (`:5432`).

### Option 1 — PowerShell Orchestrator *(Recommended on Windows / Podman 6.x)*

From `banana-project-go-api`:

```powershell
# Start Podman machine (if stopped) + launch FossFLOW Studio + open browser
.\docs\architecture\fossflow-studio.ps1 -Open

# Check status and list mounted Server Storage diagrams
.\docs\architecture\fossflow-studio.ps1 -Status

# Stop and remove the studio container
.\docs\architecture\fossflow-studio.ps1 -Stop
```

### Option 2 — Podman Kube Play / Compose

```powershell
# Declarative Podman Kube manifest
cd docs/architecture
podman kube play fossflow-pod.yaml

# Or via Compose
podman compose -f podman-compose.yml up -d
```

---

## 🗺️ Loading & Switching the 3 Architecture Views

1. Open **`http://localhost:8090`** in your browser.
2. Click **`🌐 Server Storage`** in the top toolbar.
3. Load **`Banana Project — Workspace Architecture`** (`banana-ecosystem.fossflow.json`).
4. Use the **Views selector** inside the FossFLOW canvas header/sidebar to switch seamlessly across all **3 architectural perspectives**:

| View | Focus | Key Components & Flows Modeled |
| :--- | :--- | :--- |
| **1. Ecosystem Overview** | Runtime System Context & Data Flows | **Ayurami Web Admin** (Vue 3 + TS) · **Banana Mobile POS** (Kotlin + Jetpack Compose + Spanish Voice STT/NLP + local **SQLDelight**) · **Bruno API Collection** · **Go 1.26 REST API** + **Scalar OpenAPI (`/docs`)** · **PostgreSQL 16** · **Google Sheets / Gmail Receipt Sync** · **Loki & Grafana** |
| **2. Production VPS Security Topology** | Hostinger VPS Network & Zero-Trust Boundaries | **Public DNS (`ayurami.com`)** → **Caddy Reverse Proxy (Auto TLS `:443`)** → **VPS Loopback Pod (`127.0.0.1`)** (`banana-web`, `banana-go-api`, `PostgreSQL 16`) + **SSH-Tunneled Ops Zone** (`Grafana :3005`, `Promtail/Loki`, `Cockpit + Podman :9090`) |
| **3. Local Dev & Quality Gates** | Multi-Repo Developer Workflow & Guardrails | **Developer Host** (`Web :8081`, `Bruno` + `check-sync.ps1`, **Lefthook** `testgate` >=80% TDT + `secret_scanner.py`) → **Podman `banana-pod`** (`Go API :8082`, `PostgreSQL :5432`, `pgAdmin :5050`, `Scalar /docs`) → **Local Observability & Studio** (`Loki :3100`, `Grafana :3000`, `FossFLOW :8090`) |

> **Inspecting Node Details:** Click any 3D block on the isometric grid to inspect its repository, technology stack, ports, database tables, and runtime responsibilities in the right-hand properties drawer.

---

## 💾 Saving Changes & Exporting Visual Assets (PNG / SVG)

### Persisting Edits to Git
- **Via Server Storage**: Click **`🌐 Server Storage` → Save** using the name `Banana Project — Workspace Architecture` (updates `./diagrams/banana-ecosystem.fossflow.json` directly on disk).
- **Via File Export**: Click **Menu / Export JSON** and save over `docs/architecture/diagrams/banana-ecosystem.fossflow.json`.

### Exporting High-Resolution PNG / Image Snapshots
1. Select the desired view (`1. Ecosystem Overview`, `2. Production VPS Security Topology`, or `3. Local Dev & Quality Gates`).
2. Open the top-left **FossFLOW Menu → Export as Image (PNG)** to download a transparent or light-grid high-resolution isometric snapshot for slides, ADRs, PR descriptions, or READMEs.
3. Recommended export directory for versioned static snapshots: `docs/architecture/exports/`.

---

## 🧪 Diagram-as-Code Seed Builder & Schema Validator

The initial 3-view model and all **19 bespoke 3D isometric SVG icons** (`collection: "imported"`, zero external network dependencies) are reproducible and schema-checked via [`scripts/build_seed_diagram.py`](./scripts/build_seed_diagram.py):

```powershell
# Validate existing banana-ecosystem.fossflow.json against FossFLOW Zod invariants
python docs/architecture/scripts/build_seed_diagram.py --validate-only

# Regenerate the baseline seed diagram from code (overwrites manual layout tweaks)
python docs/architecture/scripts/build_seed_diagram.py
```

The validator enforces every FossFLOW / Isoflow model invariant (`INVALID_MODEL_TO_ICON_REF`, `INVALID_VIEW_ITEM_TO_MODEL_ITEM_REF`, `INVALID_ANCHOR_TO_VIEW_ITEM_REF`, color references, string length limits, and per-view tile collision checks).

---

## 🔒 Security Rules
Per the repository's secret-prevention policy, **never** place real database passwords, JWT signing keys, Google OAuth credentials, Personal Access Tokens, or private SSH details into node descriptions, text boxes, or connector labels. Always run `python scripts/secret_scanner.py` before committing diagram updates.
