#!/usr/bin/env python3
"""
Builds and validates the Banana Project 3-view FossFLOW isometric diagram:
  docs/architecture/diagrams/banana-ecosystem.fossflow.json

Usage:
  python docs/architecture/scripts/build_seed_diagram.py
  python docs/architecture/scripts/build_seed_diagram.py --validate-only
"""

from __future__ import annotations

import base64
import json
import sys
from pathlib import Path
from typing import Any, Dict, List

SCRIPT_DIR = Path(__file__).resolve().parent
ARCH_DIR = SCRIPT_DIR.parent
OUTPUT_PATH = ARCH_DIR / "diagrams" / "banana-ecosystem.fossflow.json"


def svg_data_uri(svg_markup: str) -> str:
    compact = " ".join(svg_markup.strip().split())
    encoded = base64.b64encode(compact.encode("utf-8")).decode("ascii")
    return f"data:image/svg+xml;base64,{encoded}"


def make_iso_cube_svg(
    top_hex: str,
    left_hex: str,
    right_hex: str,
    accent_hex: str,
    badge: str,
    sub: str = "",
) -> str:
    sub_el = (
        f'<text x="60" y="56" text-anchor="middle" font-family="Segoe UI,Arial,sans-serif" '
        f'font-size="9" font-weight="700" fill="#ffffff" opacity="0.9">{sub}</text>'
        if sub
        else ""
    )
    return f"""
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 120 136" width="120" height="136">
  <polygon points="60,134 112,108 60,82 8,108" fill="#0f172a" opacity="0.18"/>
  <polygon points="60,22 108,46 60,70 12,46" fill="{top_hex}" stroke="#0f172a" stroke-width="2" stroke-linejoin="round"/>
  <polygon points="60,28 98,47 60,66 22,47" fill="none" stroke="{accent_hex}" stroke-width="1.8" opacity="0.85"/>
  <polygon points="12,46 60,70 60,122 12,98" fill="{left_hex}" stroke="#0f172a" stroke-width="2" stroke-linejoin="round"/>
  <polygon points="60,70 108,46 108,98 60,122" fill="{right_hex}" stroke="#0f172a" stroke-width="2" stroke-linejoin="round"/>
  <line x1="22" y1="64" x2="48" y2="77" stroke="{accent_hex}" stroke-width="2.5" stroke-linecap="round"/>
  <line x1="22" y1="75" x2="42" y2="85" stroke="#ffffff" stroke-width="2" stroke-linecap="round" opacity="0.65"/>
  <circle cx="25" cy="90" r="2.6" fill="{accent_hex}"/>
  <circle cx="34" cy="94.5" r="2.6" fill="#4ade80"/>
  <text x="60" y="46" text-anchor="middle" font-family="Segoe UI,Arial,sans-serif" font-size="11.5" font-weight="800" fill="#0f172a">{badge}</text>
  {sub_el}
</svg>
"""


def make_iso_cylinder_svg(
    top_hex: str,
    body_left_hex: str,
    body_right_hex: str,
    accent_hex: str,
    badge: str,
) -> str:
    return f"""
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 120 136" width="120" height="136">
  <defs>
    <linearGradient id="g_{badge.replace(' ', '')}" x1="0%" y1="0%" x2="100%" y2="0%">
      <stop offset="0%" stop-color="{body_left_hex}"/>
      <stop offset="55%" stop-color="{top_hex}"/>
      <stop offset="100%" stop-color="{body_right_hex}"/>
    </linearGradient>
  </defs>
  <ellipse cx="60" cy="122" rx="44" ry="13" fill="#0f172a" opacity="0.2"/>
  <path d="M18,38 L18,112 A42,14 0 0,0 102,112 L102,38 Z" fill="url(#g_{badge.replace(' ', '')})" stroke="#0f172a" stroke-width="2"/>
  <ellipse cx="60" cy="38" rx="42" ry="14" fill="{top_hex}" stroke="#0f172a" stroke-width="2"/>
  <ellipse cx="60" cy="38" rx="33" ry="10" fill="none" stroke="{accent_hex}" stroke-width="1.6"/>
  <path d="M18,63 A42,14 0 0,0 102,63" fill="none" stroke="#0f172a" stroke-width="1.8" opacity="0.7"/>
  <path d="M18,88 A42,14 0 0,0 102,88" fill="none" stroke="#0f172a" stroke-width="1.8" opacity="0.7"/>
  <circle cx="30" cy="56" r="2.6" fill="#4ade80"/>
  <circle cx="30" cy="81" r="2.6" fill="{accent_hex}"/>
  <circle cx="30" cy="105" r="2.6" fill="{accent_hex}"/>
  <text x="60" y="42" text-anchor="middle" font-family="Segoe UI,Arial,sans-serif" font-size="11.5" font-weight="800" fill="#0f172a">{badge}</text>
</svg>
"""


def make_iso_mobile_svg(
    top_hex: str,
    side_hex: str,
    screen_hex: str,
    accent_hex: str,
    badge: str,
) -> str:
    return f"""
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 120 136" width="120" height="136">
  <polygon points="60,132 108,108 60,84 12,108" fill="#0f172a" opacity="0.18"/>
  <polygon points="60,64 104,86 60,108 16,86" fill="{top_hex}" stroke="#0f172a" stroke-width="2" stroke-linejoin="round"/>
  <polygon points="16,86 60,108 60,120 16,98" fill="{side_hex}" stroke="#0f172a" stroke-width="2" stroke-linejoin="round"/>
  <polygon points="60,108 104,86 104,98 60,120" fill="#1e1b4b" stroke="#0f172a" stroke-width="2" stroke-linejoin="round"/>
  <polygon points="60,69 94,86 60,103 26,86" fill="{screen_hex}" stroke="{accent_hex}" stroke-width="1.6"/>
  <rect x="36" y="18" width="48" height="36" rx="8" fill="{screen_hex}" stroke="#0f172a" stroke-width="2"/>
  <text x="60" y="34" text-anchor="middle" font-family="Segoe UI,Arial,sans-serif" font-size="10.5" font-weight="800" fill="{accent_hex}">{badge}</text>
  <text x="60" y="46" text-anchor="middle" font-family="Segoe UI,Arial,sans-serif" font-size="8.5" font-weight="700" fill="#ffffff">VOICE POS</text>
</svg>
"""


def build_icons() -> List[Dict[str, Any]]:
    specs = [
        (
            "icon-ayurami-web",
            "Ayurami Web Dashboard (Vue 3)",
            make_iso_cube_svg("#fde047", "#eab308", "#ca8a04", "#10b981", "VUE 3", "AYURAMI"),
        ),
        (
            "icon-android-pos",
            "Android Voice POS (Kotlin)",
            make_iso_mobile_svg("#a78bfa", "#7c3aed", "#2e1065", "#fde047", "KOTLIN"),
        ),
        (
            "icon-voice-nlp",
            "Spanish Voice STT & NLP",
            make_iso_cube_svg("#c4b5fd", "#8b5cf6", "#6d28d9", "#38bdf8", "STT", "NLP"),
        ),
        (
            "icon-sqldelight",
            "SQLDelight Offline DB",
            make_iso_cylinder_svg("#99f6e4", "#14b8a6", "#0f766e", "#fde047", "SQLite"),
        ),
        (
            "icon-bruno-api",
            "Bruno API Collection",
            make_iso_cube_svg("#fdba74", "#f97316", "#c2410c", "#fef08a", "BRUNO", ".BRU"),
        ),
        (
            "icon-go-api",
            "Banana Go 1.26 REST API",
            make_iso_cube_svg("#7dd3fc", "#0284c7", "#0369a1", "#fde047", "GO 1.26", "API"),
        ),
        (
            "icon-scalar-docs",
            "Scalar & Swaggo OpenAPI",
            make_iso_cube_svg("#bae6fd", "#38bdf8", "#0284c7", "#ffffff", "OAS 3", "/DOCS"),
        ),
        (
            "icon-postgres",
            "PostgreSQL 16 Database",
            make_iso_cylinder_svg("#93c5fd", "#2563eb", "#1d4ed8", "#fde047", "PG 16"),
        ),
        (
            "icon-pgadmin",
            "pgAdmin 4 Console",
            make_iso_cube_svg("#a5b4fc", "#6366f1", "#4338ca", "#bae6fd", "pgAdmin", ":5050"),
        ),
        (
            "icon-google-sheets",
            "Google Sheets & Gmail Sync",
            make_iso_cube_svg("#86efac", "#16a34a", "#15803d", "#fef08a", "SHEETS", "BRE-B"),
        ),
        (
            "icon-caddy-tls",
            "Caddy Reverse Proxy (Auto TLS)",
            make_iso_cube_svg("#fed7aa", "#ea580c", "#9a3412", "#4ade80", "CADDY", "HTTPS"),
        ),
        (
            "icon-dns-cloud",
            "Public DNS & Domains",
            make_iso_cube_svg("#e0f2fe", "#0ea5e9", "#0369a1", "#fde047", "DNS", "EDGE"),
        ),
        (
            "icon-web-nginx",
            "Nginx Alpine Web Container",
            make_iso_cube_svg("#6ee7b7", "#059669", "#047857", "#fde047", "NGINX", "SPA"),
        ),
        (
            "icon-grafana",
            "Grafana Observability UI",
            make_iso_cube_svg("#fcd34d", "#d97706", "#b45309", "#fef08a", "GRAFANA", "LOGS"),
        ),
        (
            "icon-loki",
            "Promtail & Loki Log Store",
            make_iso_cylinder_svg("#cbd5e1", "#475569", "#334155", "#38bdf8", "LOKI"),
        ),
        (
            "icon-cockpit-podman",
            "Cockpit & Podman Host Ops",
            make_iso_cube_svg("#f9a8d4", "#db2777", "#9d174d", "#fde047", "PODMAN", "OPS"),
        ),
        (
            "icon-ssh-tunnel",
            "Zero-Trust SSH Bastion Tunnel",
            make_iso_cube_svg("#fca5a5", "#dc2626", "#991b1b", "#fef08a", "SSH", "TUNNEL"),
        ),
        (
            "icon-quality-gates",
            "Lefthook TDT & Secret-Guard",
            make_iso_cube_svg("#a7f3d0", "#10b981", "#047857", "#ffffff", "GATES", "80% TDT"),
        ),
        (
            "icon-fossflow",
            "FossFLOW Isometric Studio",
            make_iso_cube_svg("#fef08a", "#eab308", "#a16207", "#38bdf8", "3D DOCS", ":8090"),
        ),
        (
            "icon-authentik",
            "Authentik OIDC IAM (auth.ayurami.com)",
            make_iso_cube_svg("#fdba74", "#ea580c", "#9a3412", "#fef08a", "AUTHENTIK", "OIDC"),
        ),
    ]
    return [
        {
            "id": icon_id,
            "name": name,
            "url": svg_data_uri(svg),
            "collection": "imported",
            "isIsometric": True,
        }
        for icon_id, name, svg in specs
    ]


def conn(
    conn_id: str,
    src_item: str,
    dst_item: str,
    color: str,
    description: str = "",
    style: str = "SOLID",
    width: int = 2,
) -> Dict[str, Any]:
    c: Dict[str, Any] = {
        "id": conn_id,
        "color": color,
        "width": width,
        "style": style,
        "showArrow": True,
        "anchors": [
            {"id": f"{conn_id}-src", "ref": {"item": src_item}},
            {"id": f"{conn_id}-dst", "ref": {"item": dst_item}},
        ],
    }
    if description:
        c["description"] = description
    return c


def build_model() -> Dict[str, Any]:
    colors = [
        {"id": "col-banana", "value": "#eab308"},
        {"id": "col-emerald", "value": "#10b981"},
        {"id": "col-go", "value": "#0284c7"},
        {"id": "col-pg", "value": "#2563eb"},
        {"id": "col-mobile", "value": "#7c3aed"},
        {"id": "col-edge", "value": "#ea580c"},
        {"id": "col-obs", "value": "#dc2626"},
        {"id": "col-slate", "value": "#475569"},
        {"id": "zone-client", "value": "#fef08a"},
        {"id": "zone-api", "value": "#bae6fd"},
        {"id": "zone-data", "value": "#bbf7d0"},
        {"id": "zone-mobile", "value": "#e9d5ff"},
        {"id": "zone-edge", "value": "#fed7aa"},
        {"id": "zone-ops", "value": "#fecaca"},
    ]

    items = [
        {
            "id": "ayurami-web",
            "name": "Ayurami Web Admin (Vue 3)",
            "icon": "icon-ayurami-web",
            "description": (
                "<p><strong>Repository:</strong> <code>banana-project-web</code></p>"
                "<p><strong>Stack:</strong> Vue 3 Composition API, TypeScript, Tailwind CSS v3, ECharts.</p>"
                "<p><strong>Role:</strong> Retro-comic administrative dashboard for managing products, "
                "categories, units of measure, suppliers, purchases, users, sales, and revenue analytics.</p>"
                "<p><strong>Endpoints:</strong> Local <code>http://localhost:8081</code> | Prod <code>https://admin.ayurami.com</code></p>"
            ),
        },
        {
            "id": "android-pos",
            "name": "Banana Mobile POS (Android)",
            "icon": "icon-android-pos",
            "description": (
                "<p><strong>Repository:</strong> <code>banana-project-mobile</code></p>"
                "<p><strong>Stack:</strong> Kotlin 2.3, Jetpack Compose, Material 3, Hilt, Voyager, Retrofit + OkHttp.</p>"
                "<p><strong>Role:</strong> Voice-driven mobile point-of-sale app for fruit vendors. "
                "Syncs products, categories, JWT/refresh tokens, and sales with the Go API while supporting offline resilience.</p>"
            ),
        },
        {
            "id": "mobile-voice-nlp",
            "name": "Spanish Voice STT & NLP",
            "icon": "icon-voice-nlp",
            "description": (
                "<p><strong>Module:</strong> On-device SpeechRecognizer + Spanish NLP Parser</p>"
                "<p><strong>Role:</strong> Parses spoken Spanish orders (e.g., quantities + fruit names) "
                "and runs fuzzy string-similarity matching against the 80+ item catalog.</p>"
            ),
        },
        {
            "id": "mobile-sqldelight",
            "name": "Mobile SQLDelight (SQLite)",
            "icon": "icon-sqldelight",
            "description": (
                "<p><strong>Persistence:</strong> Local Android SQLite managed via SQLDelight + Unit of Work pattern.</p>"
                "<p><strong>Tables:</strong> <code>Product</code>, <code>Sell</code>, <code>SellItem</code> plus encrypted token storage.</p>"
            ),
        },
        {
            "id": "bruno-collection",
            "name": "Bruno API Collection",
            "icon": "icon-bruno-api",
            "description": (
                "<p><strong>Repository:</strong> <code>banana-project-bruno-collection</code></p>"
                "<p><strong>Role:</strong> Hand-authored <code>.bru</code> API test suite covering local (<code>:8082</code>) "
                "and production (<code>api.ayurami.com</code>) environments with automated JWT login/refresh rotation "
                "and <code>scripts/check-sync.ps1</code> OpenAPI parity verification.</p>"
            ),
        },
        {
            "id": "go-rest-api",
            "name": "Banana Go REST API (Go 1.26)",
            "icon": "icon-go-api",
            "description": (
                "<p><strong>Repository:</strong> <code>banana-project-go-api</code></p>"
                "<p><strong>Stack:</strong> Go 1.26 standard <code>net/http</code>, pgx/v5 pool, strict Authentik OIDC JWKS (RS256/ES256), "
                "RBAC (<code>ayurami-admin</code> / <code>ayurami-salesperson</code>), Uber Zap structured logging, robfig/cron.</p>"
                "<p><strong>Endpoints:</strong> Local <code>:8082</code> | Prod <code>https://api.ayurami.com</code></p>"
            ),
        },
        {
            "id": "scalar-openapi",
            "name": "OpenAPI Spec & Scalar UI",
            "icon": "icon-scalar-docs",
            "description": (
                "<p><strong>Route:</strong> <code>GET /docs</code> &amp; <code>/docs/swagger.json</code></p>"
                "<p><strong>Role:</strong> Single source-of-truth REST contract generated from Go handler annotations via "
                "<code>swag init</code>, verified in CI (<code>swagger-check.yml</code>) and synced with Bruno.</p>"
            ),
        },
        {
            "id": "postgresql-db",
            "name": "PostgreSQL 16 (Primary DB)",
            "icon": "icon-postgres",
            "description": (
                "<p><strong>Database:</strong> <code>banana_project_db</code> (PostgreSQL 16)</p>"
                "<p><strong>Schema:</strong> Users, refresh tokens, categories, units of measure, products, "
                "suppliers, purchases, sales, and idempotent <code>email_receipts</code>.</p>"
                "<p><strong>Migrations:</strong> Managed via <code>go run ./cmd/migrate</code> (<code>db/migrations/</code>).</p>"
            ),
        },
        {
            "id": "pgadmin-local",
            "name": "pgAdmin 4 (DB Console)",
            "icon": "icon-pgadmin",
            "description": (
                "<p><strong>Container:</strong> <code>banana-pgadmin</code> (<code>localhost:5050</code>)</p>"
                "<p><strong>Role:</strong> Local SQL inspection console pre-wired into <code>banana-pod</code> "
                "with auto-mounted server definitions.</p>"
            ),
        },
        {
            "id": "google-sheets-sync",
            "name": "Google Sheets & Receipt Sync",
            "icon": "icon-google-sheets",
            "description": (
                "<p><strong>Integration:</strong> Google Sheets API v4 + Gmail Receipt Parser</p>"
                "<p><strong>Role:</strong> Paginated 50-row ingestion from <code>Datos_Ventas</code> (Nequi / Bre-B digital payments) "
                "deduplicated by <code>message_id</code> via <code>POST /api/v1/email-receipts/sync</code> or background cron.</p>"
            ),
        },
        {
            "id": "public-dns",
            "name": "Public DNS (ayurami.com)",
            "icon": "icon-dns-cloud",
            "description": (
                "<p><strong>Domains:</strong> <code>ayurami.com</code>, <code>admin.ayurami.com</code>, <code>api.ayurami.com</code>, <code>auth.ayurami.com</code></p>"
                "<p><strong>Role:</strong> Routes public HTTPS client traffic to the Hostinger Ubuntu LTS VPS ingress.</p>"
            ),
        },
        {
            "id": "caddy-proxy",
            "name": "Caddy Reverse Proxy (TLS)",
            "icon": "icon-caddy-tls",
            "description": (
                "<p><strong>Ingress:</strong> Public TCP <code>:80</code> / <code>:443</code> with automatic Let's Encrypt HTTPS</p>"
                "<p><strong>Routing:</strong> Terminates TLS and proxies <code>admin.ayurami.com</code> to loopback <code>banana-web</code>, "
                "<code>api.ayurami.com</code> to loopback <code>banana-go-api</code>, and <code>auth.ayurami.com</code> to loopback <code>authentik-server</code>.</p>"
            ),
        },
        {
            "id": "prod-web-nginx",
            "name": "banana-web (Nginx Container)",
            "icon": "icon-web-nginx",
            "description": (
                "<p><strong>Container:</strong> Production Vue 3 SPA bundle served by Nginx Alpine</p>"
                "<p><strong>Binding:</strong> Strictly bound to VPS loopback (<code>127.0.0.1:3000 -&gt; :8080</code>) behind Caddy.</p>"
            ),
        },
        {
            "id": "loki-promtail",
            "name": "Promtail & Loki Logs",
            "icon": "icon-loki",
            "description": (
                "<p><strong>Containers:</strong> <code>loki-banana</code> (<code>:3100</code>) + <code>promtail-banana</code></p>"
                "<p><strong>Role:</strong> Collects and indexes structured Uber Zap JSON logs, HTTP request traces, "
                "and database audit events across the API and containers.</p>"
            ),
        },
        {
            "id": "grafana-ops",
            "name": "Grafana Observability",
            "icon": "icon-grafana",
            "description": (
                "<p><strong>Container:</strong> <code>grafana-banana</code> (Local <code>:3000</code> | Prod loopback <code>127.0.0.1:3005</code>)</p>"
                "<p><strong>Role:</strong> Provisioned operational dashboards for live log correlation, error rates, and latency.</p>"
            ),
        },
        {
            "id": "cockpit-podman",
            "name": "Cockpit & Podman Host UI",
            "icon": "icon-cockpit-podman",
            "description": (
                "<p><strong>Service:</strong> VPS Host &amp; Rootless/Podman Container Control Plane (<code>127.0.0.1:9090</code>)</p>"
                "<p><strong>Role:</strong> Manages container lifecycle, systemd units, CPU/RAM metrics, and storage volumes.</p>"
            ),
        },
        {
            "id": "ssh-bastion-tunnel",
            "name": "Admin SSH Port-Forward",
            "icon": "icon-ssh-tunnel",
            "description": (
                "<p><strong>Zero-Trust Ops Access:</strong> Local SSH port forwarding (<code>-L 3005</code>, <code>-L 9090</code>)</p>"
                "<p><strong>Role:</strong> Keeps Grafana, Cockpit, and PostgreSQL completely invisible to the public internet.</p>"
            ),
        },
        {
            "id": "quality-gates",
            "name": "Lefthook TDT & Secret-Guard",
            "icon": "icon-quality-gates",
            "description": (
                "<p><strong>Pre-Commit &amp; CI Gates:</strong></p>"
                "<p>- <code>go run ./cmd/testgate -staged</code>: Enforces table-driven unit tests &amp; &gt;=80% file coverage.</p>"
                "<p>- <code>python scripts/secret_scanner.py</code>: Blocks hardcoded tokens, keys, and <code>.env</code> leaks.</p>"
            ),
        },
        {
            "id": "fossflow-studio",
            "name": "FossFLOW Studio (:8090)",
            "icon": "icon-fossflow",
            "description": (
                "<p><strong>Container:</strong> <code>fossflow-banana</code> (<code>http://localhost:8090</code>)</p>"
                "<p><strong>Role:</strong> Interactive 3D isometric architecture canvas persisting JSON models "
                "directly into <code>docs/architecture/diagrams/</code>.</p>"
            ),
        },
        {
            "id": "authentik-iam",
            "name": "Authentik OIDC IAM (auth.ayurami.com)",
            "icon": "icon-authentik",
            "description": (
                "<p><strong>Stack:</strong> Authentik 2025.10 (MIT open-source, PostgreSQL-only, zero Redis) on <code>banana-net</code></p>"
                "<p><strong>Binding:</strong> VPS loopback <code>127.0.0.1:9000</code> behind Caddy TLS at <code>https://auth.ayurami.com</code></p>"
                "<p><strong>Role:</strong> Centralized OIDC/PKCE IdP, strong password policy, MFA/Passkeys, brute-force lockout, and RBAC groups.</p>"
            ),
        },
    ]

    views = [
        # =====================================================================
        # VIEW 1: Ecosystem Overview (Apps, API, DB, External Integrations)
        # =====================================================================
        {
            "id": "view-ecosystem-overview",
            "name": "1. Ecosystem Overview",
            "description": "End-to-end interactions across Web, Android Voice POS, Bruno, Go REST API, PostgreSQL 16, Google Sheets, and Observability.",
            "rectangles": [
                {"id": "v1-zone-clients", "color": "zone-client", "from": {"x": -8, "y": -6}, "to": {"x": -4, "y": -2}},
                {"id": "v1-zone-mobile", "color": "zone-mobile", "from": {"x": -9, "y": 0}, "to": {"x": -4, "y": 8}},
                {"id": "v1-zone-api", "color": "zone-api", "from": {"x": -1, "y": -5}, "to": {"x": 3, "y": 6}},
                {"id": "v1-zone-data", "color": "zone-data", "from": {"x": 6, "y": -5}, "to": {"x": 10, "y": 3}},
                {"id": "v1-zone-obs", "color": "zone-ops", "from": {"x": 6, "y": 5}, "to": {"x": 10, "y": 9}},
            ],
            "textBoxes": [
                {"id": "v1-txt-web", "tile": {"x": -8, "y": -7}, "content": "Web Admin Tier", "fontSize": 0.6, "orientation": "X"},
                {"id": "v1-txt-mob", "tile": {"x": -9, "y": -1}, "content": "Mobile POS & API Testing", "fontSize": 0.6, "orientation": "X"},
                {"id": "v1-txt-api", "tile": {"x": -1, "y": -6}, "content": "Core Go API Tier", "fontSize": 0.6, "orientation": "X"},
                {"id": "v1-txt-data", "tile": {"x": 6, "y": -6}, "content": "Data & Cloud Sync", "fontSize": 0.6, "orientation": "X"},
                {"id": "v1-txt-obs", "tile": {"x": 6, "y": 4}, "content": "Observability", "fontSize": 0.6, "orientation": "X"},
            ],
            "items": [
                {"id": "ayurami-web", "tile": {"x": -6, "y": -4}},
                {"id": "android-pos", "tile": {"x": -5, "y": 2}},
                {"id": "mobile-voice-nlp", "tile": {"x": -8, "y": 1}},
                {"id": "mobile-sqldelight", "tile": {"x": -8, "y": 4}},
                {"id": "bruno-collection", "tile": {"x": -5, "y": 7}},
                {"id": "authentik-iam", "tile": {"x": 1, "y": -4}},
                {"id": "go-rest-api", "tile": {"x": 1, "y": -1}},
                {"id": "scalar-openapi", "tile": {"x": 1, "y": 4}},
                {"id": "postgresql-db", "tile": {"x": 8, "y": -3}},
                {"id": "google-sheets-sync", "tile": {"x": 8, "y": 1}},
                {"id": "loki-promtail", "tile": {"x": 7, "y": 6}},
                {"id": "grafana-ops", "tile": {"x": 9, "y": 8}},
            ],
            "connectors": [
                conn("v1-c-web-api", "ayurami-web", "go-rest-api", "col-banana", "HTTPS REST + OIDC JWT"),
                conn("v1-c-web-auth", "ayurami-web", "authentik-iam", "col-edge", "OIDC PKCE SSO"),
                conn("v1-c-pos-auth", "android-pos", "authentik-iam", "col-edge", "AppAuth PKCE"),
                conn("v1-c-api-auth", "go-rest-api", "authentik-iam", "col-go", "JWKS RS256 Verify", "DASHED"),
                conn("v1-c-voice-pos", "mobile-voice-nlp", "android-pos", "col-mobile", "Parsed Spanish Order"),
                conn("v1-c-pos-sqlite", "android-pos", "mobile-sqldelight", "col-emerald", "Offline SQLDelight"),
                conn("v1-c-pos-api", "android-pos", "go-rest-api", "col-mobile", "Retrofit + JWT + Trace"),
                conn("v1-c-bruno-api", "bruno-collection", "go-rest-api", "col-edge", "Auth & Endpoint Tests", "DASHED"),
                conn("v1-c-bruno-oas", "bruno-collection", "scalar-openapi", "col-edge", "check-sync.ps1", "DOTTED"),
                conn("v1-c-api-oas", "go-rest-api", "scalar-openapi", "col-go", "swag init (/docs)"),
                conn("v1-c-api-pg", "go-rest-api", "postgresql-db", "col-pg", "pgx/v5 Pool (:5432)"),
                conn("v1-c-api-sheets", "go-rest-api", "google-sheets-sync", "col-emerald", "Batch Sync / Cron"),
                conn("v1-c-api-loki", "go-rest-api", "loki-promtail", "col-obs", "Zap JSON Logs", "DASHED"),
                conn("v1-c-loki-graf", "loki-promtail", "grafana-ops", "col-obs", "LogQL Dashboards"),
            ],
        },
        # =====================================================================
        # VIEW 2: Production Hostinger VPS Security Topology
        # =====================================================================
        {
            "id": "view-prod-vps-topology",
            "name": "2. Production VPS Security Topology",
            "description": "Zero-trust Hostinger VPS deployment: Caddy HTTPS ingress, 127.0.0.1 loopback containers, and SSH-tunneled observability.",
            "rectangles": [
                {"id": "v2-zone-public", "color": "zone-client", "from": {"x": -10, "y": -5}, "to": {"x": -7, "y": 5}},
                {"id": "v2-zone-dmz", "color": "zone-edge", "from": {"x": -4, "y": -3}, "to": {"x": -1, "y": 3}},
                {"id": "v2-zone-loopback", "color": "zone-api", "from": {"x": 2, "y": -5}, "to": {"x": 9, "y": 3}},
                {"id": "v2-zone-ops", "color": "zone-ops", "from": {"x": 2, "y": 6}, "to": {"x": 9, "y": 11}},
            ],
            "textBoxes": [
                {"id": "v2-txt-pub", "tile": {"x": -10, "y": -6}, "content": "Public Internet & Clients", "fontSize": 0.6, "orientation": "X"},
                {"id": "v2-txt-dmz", "tile": {"x": -4, "y": -4}, "content": "HTTPS Edge (:443)", "fontSize": 0.6, "orientation": "X"},
                {"id": "v2-txt-loop", "tile": {"x": 2, "y": -6}, "content": "VPS Loopback Pod (127.0.0.1)", "fontSize": 0.6, "orientation": "X"},
                {"id": "v2-txt-ops", "tile": {"x": 2, "y": 5}, "content": "Zero-Trust Ops (SSH Tunnel Only)", "fontSize": 0.6, "orientation": "X"},
            ],
            "items": [
                {"id": "ayurami-web", "tile": {"x": -9, "y": -4}},
                {"id": "public-dns", "tile": {"x": -8, "y": 0}},
                {"id": "android-pos", "tile": {"x": -9, "y": 4}},
                {"id": "caddy-proxy", "tile": {"x": -2, "y": 0}},
                {"id": "authentik-iam", "tile": {"x": 6, "y": -5}},
                {"id": "prod-web-nginx", "tile": {"x": 4, "y": -3}},
                {"id": "go-rest-api", "tile": {"x": 4, "y": 1}},
                {"id": "postgresql-db", "tile": {"x": 8, "y": 1}},
                {"id": "google-sheets-sync", "tile": {"x": 8, "y": -3}},
                {"id": "ssh-bastion-tunnel", "tile": {"x": -3, "y": 8}},
                {"id": "loki-promtail", "tile": {"x": 4, "y": 7}},
                {"id": "grafana-ops", "tile": {"x": 7, "y": 7}},
                {"id": "cockpit-podman", "tile": {"x": 7, "y": 10}},
            ],
            "connectors": [
                conn("v2-c-web-dns", "ayurami-web", "public-dns", "col-banana", "admin.ayurami.com"),
                conn("v2-c-pos-dns", "android-pos", "public-dns", "col-mobile", "api.ayurami.com"),
                conn("v2-c-dns-caddy", "public-dns", "caddy-proxy", "col-edge", "TLS 1.3 (:443)"),
                conn("v2-c-caddy-web", "caddy-proxy", "prod-web-nginx", "col-emerald", "127.0.0.1:3000"),
                conn("v2-c-caddy-auth", "caddy-proxy", "authentik-iam", "col-edge", "127.0.0.1:9000"),
                conn("v2-c-caddy-api", "caddy-proxy", "go-rest-api", "col-go", "127.0.0.1:8080"),
                conn("v2-c-api-auth", "go-rest-api", "authentik-iam", "col-go", "JWKS RS256", "DASHED"),
                conn("v2-c-api-pg", "go-rest-api", "postgresql-db", "col-pg", "127.0.0.1:5432"),
                conn("v2-c-api-sheets", "go-rest-api", "google-sheets-sync", "col-emerald", "HTTPS OAuth2"),
                conn("v2-c-api-loki", "go-rest-api", "loki-promtail", "col-obs", "Promtail Scrape", "DASHED"),
                conn("v2-c-loki-graf", "loki-promtail", "grafana-ops", "col-obs", "LogQL Query"),
                conn("v2-c-ssh-graf", "ssh-bastion-tunnel", "grafana-ops", "col-obs", "SSH -L 3005", "DASHED"),
                conn("v2-c-ssh-cockpit", "ssh-bastion-tunnel", "cockpit-podman", "col-obs", "SSH -L 9090", "DASHED"),
            ],
        },
        # =====================================================================
        # VIEW 3: Local Dev Stack, Podman & Quality Gates
        # =====================================================================
        {
            "id": "view-local-dev-stack",
            "name": "3. Local Dev & Quality Gates",
            "description": "Local developer workflow orchestrated by dev.ps1, banana-pod.yaml, Lefthook TDT/Secret gates, and FossFLOW Studio (:8090).",
            "rectangles": [
                {"id": "v3-zone-host", "color": "zone-client", "from": {"x": -9, "y": -5}, "to": {"x": -5, "y": 7}},
                {"id": "v3-zone-pod", "color": "zone-api", "from": {"x": -2, "y": -5}, "to": {"x": 4, "y": 4}},
                {"id": "v3-zone-tools", "color": "zone-data", "from": {"x": 7, "y": -5}, "to": {"x": 11, "y": 7}},
            ],
            "textBoxes": [
                {"id": "v3-txt-host", "tile": {"x": -9, "y": -6}, "content": "Developer Host & Git Gates", "fontSize": 0.6, "orientation": "X"},
                {"id": "v3-txt-pod", "tile": {"x": -2, "y": -6}, "content": "Podman banana-pod (dev.ps1)", "fontSize": 0.6, "orientation": "X"},
                {"id": "v3-txt-tools", "tile": {"x": 7, "y": -6}, "content": "Observability & 3D Studio", "fontSize": 0.6, "orientation": "X"},
            ],
            "items": [
                {"id": "ayurami-web", "tile": {"x": -7, "y": -3}},
                {"id": "bruno-collection", "tile": {"x": -7, "y": 1}},
                {"id": "quality-gates", "tile": {"x": -7, "y": 5}},
                {"id": "go-rest-api", "tile": {"x": 0, "y": -3}},
                {"id": "scalar-openapi", "tile": {"x": 0, "y": 2}},
                {"id": "postgresql-db", "tile": {"x": 3, "y": -3}},
                {"id": "pgadmin-local", "tile": {"x": 3, "y": 2}},
                {"id": "loki-promtail", "tile": {"x": 9, "y": -3}},
                {"id": "grafana-ops", "tile": {"x": 9, "y": 1}},
                {"id": "fossflow-studio", "tile": {"x": 9, "y": 5}},
            ],
            "connectors": [
                conn("v3-c-web-api", "ayurami-web", "go-rest-api", "col-banana", ":8081 -> :8082"),
                conn("v3-c-bruno-api", "bruno-collection", "go-rest-api", "col-edge", "Local Env (:8082)"),
                conn("v3-c-bruno-oas", "bruno-collection", "scalar-openapi", "col-edge", "check-sync.ps1", "DOTTED"),
                conn("v3-c-gates-api", "quality-gates", "go-rest-api", "col-emerald", "TDT >=80% & Secret Scan", "DASHED"),
                conn("v3-c-api-oas", "go-rest-api", "scalar-openapi", "col-go", "/docs/swagger.json"),
                conn("v3-c-api-pg", "go-rest-api", "postgresql-db", "col-pg", "Pod localhost:5432"),
                conn("v3-c-pgadmin-pg", "pgadmin-local", "postgresql-db", "col-pg", ":5050 -> :5432", "DASHED"),
                conn("v3-c-api-loki", "go-rest-api", "loki-promtail", "col-obs", "Logs -> :3100", "DASHED"),
                conn("v3-c-loki-graf", "loki-promtail", "grafana-ops", "col-obs", "Grafana (:3000)"),
                conn("v3-c-gates-foss", "quality-gates", "fossflow-studio", "col-banana", "Git-Tracked JSON (:8090)", "DOTTED"),
            ],
        },
    ]

    return {
        "id": "banana-ecosystem.fossflow",
        "name": "Banana Project — Workspace Architecture",
        "title": "Banana Project — Workspace Architecture",
        "version": "1.0.0",
        "description": (
            "Interactive 3-view isometric software architecture for the Banana Project / Ayurami "
            "ecosystem (Web, Mobile Voice POS, Go REST API, Bruno, PostgreSQL 16, Google Sheets, "
            "Caddy, Podman, and Grafana/Loki)."
        ),
        "fitToScreen": True,
        "icons": build_icons(),
        "colors": colors,
        "items": items,
        "views": views,
    }


def validate_fossflow_model(model: Dict[str, Any]) -> List[str]:
    """Replicates FossFLOW's Zod + superRefine validation.ts invariants."""
    errors: List[str] = []

    if not isinstance(model.get("title"), str) or len(model["title"]) > 100:
        errors.append("model.title must be a string <= 100 chars")
    if "description" in model and len(model["description"]) > 1000:
        errors.append("model.description exceeds 1000 chars")

    icon_ids = {i["id"] for i in model.get("icons", [])}
    color_ids = {c["id"] for c in model.get("colors", [])}
    item_ids = set()

    for c in model.get("colors", []):
        if len(c.get("value", "")) > 7:
            errors.append(f"color {c.get('id')} value exceeds 7 chars: {c.get('value')}")

    for icon in model.get("icons", []):
        if len(icon.get("name", "")) > 100:
            errors.append(f"icon {icon.get('id')} name exceeds 100 chars")
        if icon.get("collection") != "imported":
            errors.append(f"custom icon {icon.get('id')} must use collection='imported'")

    for item in model.get("items", []):
        iid = item["id"]
        if iid in item_ids:
            errors.append(f"duplicate model item id: {iid}")
        item_ids.add(iid)
        if len(item.get("name", "")) > 100:
            errors.append(f"item {iid} name exceeds 100 chars")
        if len(item.get("description", "")) > 1000:
            errors.append(f"item {iid} description exceeds 1000 chars ({len(item['description'])})")
        if item.get("icon") and item["icon"] not in icon_ids:
            errors.append(f"INVALID_MODEL_TO_ICON_REF: item {iid} -> {item.get('icon')}")

    for view in model.get("views", []):
        vid = view["id"]
        if len(view.get("name", "")) > 100:
            errors.append(f"view {vid} name exceeds 100 chars")
        if len(view.get("description", "")) > 1000:
            errors.append(f"view {vid} description exceeds 1000 chars")

        view_item_ids = set()
        used_tiles = {}
        for vi in view.get("items", []):
            vi_id = vi["id"]
            if vi_id not in item_ids:
                errors.append(f"INVALID_VIEW_ITEM_TO_MODEL_ITEM_REF: view {vid} -> {vi_id}")
            if vi_id in view_item_ids:
                errors.append(f"duplicate item {vi_id} in view {vid}")
            view_item_ids.add(vi_id)
            tile_key = (vi["tile"]["x"], vi["tile"]["y"])
            if tile_key in used_tiles:
                errors.append(
                    f"tile collision in view {vid} at {tile_key}: {used_tiles[tile_key]} and {vi_id}"
                )
            used_tiles[tile_key] = vi_id

        for rect in view.get("rectangles", []):
            if rect.get("color") and rect["color"] not in color_ids:
                errors.append(f"INVALID_RECTANGLE_COLOR_REF: {rect['id']} in {vid}")
            if "name" in rect:
                errors.append(f"rectangle {rect['id']} should not have non-schema 'name' key")

        for tb in view.get("textBoxes", []):
            if len(tb.get("content", "")) > 100:
                errors.append(f"textBox {tb['id']} content exceeds 100 chars")
            if tb.get("orientation") not in (None, "X", "Y"):
                errors.append(f"textBox {tb['id']} invalid orientation {tb.get('orientation')}")

        for conn_obj in view.get("connectors", []):
            cid = conn_obj["id"]
            if conn_obj.get("color") and conn_obj["color"] not in color_ids:
                errors.append(f"INVALID_CONNECTOR_COLOR_REF: {cid} in {vid}")
            if len(conn_obj.get("description", "")) > 1000:
                errors.append(f"connector {cid} description exceeds 1000 chars")
            anchors = conn_obj.get("anchors", [])
            if len(anchors) < 2:
                errors.append(f"CONNECTOR_TOO_FEW_ANCHORS: {cid} in {vid}")
            for anc in anchors:
                ref = anc.get("ref", {})
                if len(ref) != 1:
                    errors.append(f"INVALID_ANCHOR_REF: {anc.get('id')} in {cid}")
                if "item" in ref and ref["item"] not in view_item_ids:
                    errors.append(
                        f"INVALID_ANCHOR_TO_VIEW_ITEM_REF: {cid} anchor -> {ref['item']} not in {vid}"
                    )

    return errors


def main() -> int:
    if "--validate-only" in sys.argv:
        if not OUTPUT_PATH.exists():
            print(f"ERROR: Missing diagram file at {OUTPUT_PATH}", file=sys.stderr)
            return 1
        data = json.loads(OUTPUT_PATH.read_text(encoding="utf-8"))
        errs = validate_fossflow_model(data)
        if errs:
            for e in errs:
                print(f"VALIDATION ERROR: {e}", file=sys.stderr)
            return 1
        print(
            f"OK: {OUTPUT_PATH.name} passed FossFLOW schema validation "
            f"({len(data['icons'])} icons, {len(data['items'])} items, {len(data['views'])} views)."
        )
        return 0

    model = build_model()
    errs = validate_fossflow_model(model)
    if errs:
        for e in errs:
            print(f"VALIDATION ERROR: {e}", file=sys.stderr)
        return 1

    OUTPUT_PATH.parent.mkdir(parents=True, exist_ok=True)
    OUTPUT_PATH.write_text(json.dumps(model, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print(
        f"Generated & validated {OUTPUT_PATH} "
        f"({len(model['icons'])} custom isometric icons, "
        f"{len(model['items'])} components, "
        f"{len(model['views'])} switchable views)."
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
