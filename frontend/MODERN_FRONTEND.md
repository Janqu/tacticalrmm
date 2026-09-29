# Modern Frontend Migration · Q-DT Tactical RMM

Diese Branch (`feature/modern-frontend`) bringt das Frontend auf ein modernes
UI-Fundament und liefert eine Migrations-Vorlage für die Bestandsviews.

## Was in dieser Branch steckt

### 1. Toolchain

| Layer | Vorher | Jetzt |
| --- | --- | --- |
| Framework | Vue 3.5 / Vite / Quasar 2.18 | unverändert |
| TypeScript | 5.9 | 5.9 (strenger durch `typescript-eslint`) |
| ESLint | 8 (.eslintrc.js) | **9 (Flat Config `eslint.config.js`)** |
| Prettier | 3 (kein Format-Standard im Repo) | 3 mit `.prettierrc.json` |
| Build | Quasar CLI | unverändert, alles in `quasar.config.js` |

ESLint 9 läuft jetzt mit `@typescript-eslint` v8, `eslint-plugin-vue` v10 und
`vue-eslint-parser` v10. Die Quasar-Komponenten unter
`src/components/ui/**` (unsere shadcn-vue-Library) sind per Override von der
Multi-Word-Namensregel befreit.

### 2. Tailwind CSS 4 + shadcn-vue (Reka UI)

```text
tailwindcss       4.3.3
@tailwindcss/postcss 4.3.3
reka-ui           2.10.5   (Radix-Vue-Nachfolger)
lucide-vue-next   1.0.0
class-variance-authority 0.7.1
clsx              2.1.1
tailwind-merge    3.7.0
tw-animate-css    1.4.0
shadcn-vue        2.8.2    (CLI, neue Komponenten via `pnpm ui:add`)
```

Die PostCSS-Pipeline liegt in `postcss.config.js`. Tailwind v4 nutzt keine
`tailwind.config.js` mehr — alle Tokens werden in `src/css/app.css` über
`@theme` und CSS-Variablen definiert. shadcn-vue-Komponenten liegen unter
`src/components/ui/` und sind über die `@/components/ui`-Alias erreichbar
(siehe `components.json`).

### 3. Design-System (Linear-Style)

Tokens in `src/css/app.css`:

- **Neutralpalette:** `oklch`-basiertes Slate (warm-nüchtern, leicht blau-grün
  getönt)
- **Brand-Akzent:** QDT-Magenta (`oklch(0.42 0.18 8)`), im Dark Mode
  Peach (`oklch(0.72 0.16 8)`) — bleibt als Marken-Farbton erhalten
- **Typografie:** Inter Variable (Sans) + JetBrains Mono Variable (Code,
  Badges, Metric-Strips)
- **Radii:** 6 / 8 / 10 / 14 / 18 px (`--radius-sm` bis `--radius-2xl`)
- **Dark Mode:** über `@custom-variant dark (&:where(.dark, .dark *))`,
  gesteuert vom neuen `useTheme()`-Composable, das parallel `Quasar.Dark`
  setzt, damit die Legacy-Components weiterhin mitspielen.

### 4. Komponenten-Inventar (shadcn-vue new-york)

Verfügbar unter `@/components/ui/`:

- `Button.vue` (Variants: `default | destructive | outline | secondary | ghost | link | brand`, Sizes: `default | sm | lg | xl | icon`)
- `Card.vue` + `CardHeader | CardTitle | CardDescription | CardContent | CardFooter`
- `Input.vue`, `Label.vue`
- `Dialog.vue` + `DialogFooter.vue` (Reka UI, mit Overlays, ESC, Fokus-Trap)
- `Sheet.vue` (Side-Panel, 4 Seiten)
- `DropdownMenu.vue` + `DropdownMenuItem | Label | Separator` (Reka UI)
- `Avatar.vue`, `Badge.vue` (8 Variants), `Separator.vue`

Migration weiterer Komponenten:

```bash
npm run ui:add -- tooltip tabs accordion popover select
```

### 5. Pinia (Vuex → Pinia Migration komplett)

Vier fokussierte Pinia-Stores ersetzen den monolithischen Vuex-Store
vollständig. **Alle 47 Bestandscallsites sind per Codemod (`scripts/codemod-vuex-to-pinia.mjs`)
auf direkte Pinia-Nutzung migriert.** Der Compat-Shim ist entfernt, das
`vuex`-Paket ist aus `package.json` raus.

```text
src/stores/
├─ auth.ts        (existiert)
├─ clients.ts     ← useClientsStore()  · tree, selection, splitter
├─ agents.ts      ← useAgentsStore()   · agents list, table state
├─ dashboard.ts   ← useDashboardStore()· table/tab height, dash colors
├─ config.ts      ← useConfigStore()   · dateFormat, AI flags, versions,
│                                       refreshDashboard(), getDashInfo(),
│                                       checkVer(), reload()
└─ index.ts       ← Barrel: default = Pinia-Instanz, named = alle Stores
```

#### Verwendung

```ts
import { useClientsStore, useConfigStore } from "@/stores";

const clients = useClientsStore();
clients.setSelectedTree("Client|42");
await clients.loadTree();

const config = useConfigStore();
await config.refreshDashboard();
```

In Options-API-Komponenten (vorhandene Sub-Components) mit Pinias
`mapState`-Helper:

```ts
import { mapState as piniaMapState } from "pinia";
import { useClientsStore, useDashboardStore } from "@/stores";

export default {
  computed: {
    ...piniaMapState(useClientsStore, ["tree", "treeReady"]),
    ...piniaMapState(useDashboardStore, ["dashInfoColor", "dashWarningColor"]),
  },
};
```

### 6. Showcase-Views

| Datei | Zweck |
| --- | --- |
| `src/views/LoginView.vue` | Komplett migriert auf shadcn-vue. Split-Layout: Brand-Hero links (animated gradient mesh, monospace stats), Login-Card rechts. 2FA-Dialog via `Dialog.vue`. Theme-Toggle integriert. Nutzt `useAuthStore` (Pinia) direkt. |
| `src/views/ModernDashboard.vue` | Neue Route `/modern` — Top-Bar mit Navigation + Avatar-Dropdown, KPI-Cards, CSS-only-Chart, Activity-Feed, Badge-Inventar. Reine Vorlage, kein Vuex/Bootstrap-State. |
| `src/views/DashboardView.vue` | Unverändert. Alte Bestandsansicht (Vuex-getrieben, läuft via Shim). |
| `src/composables/useTheme.ts` | Persistenter Theme-Toggle (Quasar-kompatibel). |
| `src/lib/utils.ts` | `cn()`-Helper (Tailwind class merging). |

## Routing

```js
{
  path: "/",
  component: MainLayout,
  children: [
    { path: "", name: "Dashboard", component: DashboardView },        // legacy
    { path: "modern", name: "ModernDashboard", component: ModernDashboard }, // NEU
    ...
  ],
},
```

Login: `/login` → komplett neu.

## Nächste Phasen (offen)

### Phase 4: ✅ Vuex → Pinia Migration (abgeschlossen)

- 47 Dateien per Codemod auf direkte Pinia-Nutzung migriert (Pattern siehe
  Migration-Tabelle weiter unten)
- `src/store/index.js`, `src/store/store-flag.d.ts`, `vuex`-Dep entfernt
- `src/stores/index.ts` als Barrel mit Pinia-Default-Export angelegt

### Phase 5: Restliche Views (`AgentView`, `InitialSetup`, `TOTPSetup`,
`TakeControl`, `WebTerminal`, `WebVNC`, `RemoteBackground`,
`SessionExpired`, `NotFound`, ~70 Komponenten) auf shadcn-vue portieren.

Empfohlene Reihenfolge (meistgenutzt zuerst):

1. `AgentView` (Agent-Tabelle → `DataTable`-Migration)
2. `FileBar.vue` (das globale Menü oben)
3. Modale (EditAgent, EditClient, EditSite, etc.)
4. Settings (`CoreSettings.vue`)
5. SNMP/QDT-Komponenten (Custom-First)

### Phase 6: Charts

ApexCharts durch shadcn-vue-konforme Charts ersetzen. Empfehlung:
`@unovis/vue` oder handgebaute CSS-Charts (siehe ModernDashboard).

## Lokal testen

```bash
npm run dev      # quasar dev (https://localhost:9000)
npm run build    # quasar build → ./dist
npm run lint     # ESLint 9 Flat Config
npm run format   # Prettier
npm run ui:add -- <component>
```

## Hinweise

- Quasar bleibt für Monaco, xterm, Notify und globale Dialoge erhalten —
  vollständige Substitution wäre Wochenarbeit und bringt keinen Mehrwert.
- `app.sass` enthält weiterhin das alte Quasar-Polish für die Übergangsphase.
  Sobald alle Views auf shadcn-vue sind, kann die Datei weg.
- Tailwind v4 nutzt **keine** `tailwind.config.js`. Tokens werden in
  `app.css` per `@theme inline` gesetzt. Für Erweiterungen: dort
  ergänzen, nicht in einer Config-Datei.