<template>
  <q-layout view="hHh Lpr fff" class="modern-shell">
    <q-page-container>
      <q-page class="p-0">
                                                  
        <header
          class="sticky top-0 z-40 flex h-14 items-center gap-4 border-b border-border/60 bg-background/80 px-6 backdrop-blur-md"
        >
          <div class="flex items-center gap-2.5">
            <div
              class="flex h-7 w-7 items-center justify-center rounded-md bg-foreground text-background"
            >
              <span class="font-mono text-xs font-bold">Q</span>
            </div>
            <span class="text-sm font-semibold tracking-tight">QDT RMM</span>
            <Badge variant="outline" class="font-mono text-[10px]">v0.101.64</Badge>
          </div>

          <Separator orientation="vertical" class="h-5" />

          <nav class="hidden items-center gap-1 text-sm text-muted-foreground md:flex">
            <a class="rounded-md px-3 py-1.5 font-medium text-foreground" href="#">Dashboard</a>
            <a class="rounded-md px-3 py-1.5 transition-colors hover:text-foreground" href="#">Agents</a>
            <a class="rounded-md px-3 py-1.5 transition-colors hover:text-foreground" href="#">Checks</a>
            <a class="rounded-md px-3 py-1.5 transition-colors hover:text-foreground" href="#">Alerts</a>
            <a class="rounded-md px-3 py-1.5 transition-colors hover:text-foreground" href="#">Reports</a>
          </nav>

          <div class="ml-auto flex items-center gap-2">
            <Button variant="ghost" size="icon" aria-label="Search">
              <Search class="h-4 w-4" />
            </Button>
            <Button variant="ghost" size="icon" :aria-label="theme.isDark.value ? 'Light' : 'Dark'" @click="theme.toggle()">
              <Sun v-if="theme.isDark.value" class="h-4 w-4" />
              <Moon v-else class="h-4 w-4" />
            </Button>
            <DropdownMenu>
              <template #trigger>
                <Button variant="ghost" size="icon" aria-label="Account">
                  <Avatar fallback="JD" size="sm" />
                </Button>
              </template>
              <template #default="{ item, separator }">
                <label class="px-2 py-1.5 text-xs font-semibold text-muted-foreground">
                  Angemeldet als j.doerr
                </label>
                <component :is="separator" />
                <component :is="item" class="gap-2">
                  <User class="h-4 w-4" /> Profil
                </component>
                <component :is="item" class="gap-2">
                  <Settings class="h-4 w-4" /> Einstellungen
                </component>
                <component :is="separator" />
                <component :is="item" class="gap-2 text-destructive focus:text-destructive">
                  <LogOut class="h-4 w-4" /> Abmelden
                </component>
              </template>
            </DropdownMenu>
          </div>
        </header>

                                               
        <main class="mx-auto max-w-7xl space-y-8 px-6 py-8">
                                  
          <section class="flex flex-wrap items-end justify-between gap-4">
            <div class="space-y-1">
              <p class="font-mono text-xs uppercase tracking-widest text-muted-foreground">
                good {{ morning}}
              </p>
              <h1 class="text-3xl font-semibold tracking-tight">
                Guten Morgen, Jan
              </h1>
              <p class="text-sm text-muted-foreground">
                Du hast <span class="font-semibold text-foreground">3 offene Alerts</span> · letzte Aktualisierung vor 12s
              </p>
            </div>
            <div class="flex gap-2">
              <Button variant="outline" size="sm">
                <RefreshCcw class="h-4 w-4" /> Sync
              </Button>
              <Button variant="brand" size="sm">
                <Plus class="h-4 w-4" /> Agent deployen
              </Button>
            </div>
          </section>

                            
          <section class="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
            <Card v-for="kpi in kpis" :key="kpi.label" class="relative overflow-hidden">
              <div class="flex items-start justify-between">
                <div class="space-y-1">
                  <p class="text-xs font-medium uppercase tracking-wider text-muted-foreground">
                    {{ kpi.label }}
                  </p>
                  <p class="text-2xl font-semibold tracking-tight">{{ kpi.value }}</p>
                </div>
                <div
                  :class="[ 'flex h-9 w-9 items-center justify-center rounded-md', kpi.bg, ]"
                >
                  <component :is="kpi.icon" class="h-4 w-4" :class="kpi.fg" />
                </div>
              </div>
              <div class="mt-3 flex items-center gap-2 text-xs">
                <Badge :variant="kpi.trend.startsWith('+') ? 'success' : 'destructive'" class="gap-1 font-mono">
                  <ArrowUpRight v-if="kpi.trend.startsWith('+')" class="h-3 w-3" />
                  <ArrowDownRight v-else class="h-3 w-3" />
                  {{ kpi.trend }}
                </Badge>
                <span class="text-muted-foreground">vs. letzte Woche</span>
              </div>
            </Card>
          </section>

                                                     
          <section class="grid gap-6 lg:grid-cols-3">
            <Card class="lg:col-span-2">
              <CardHeader class="flex flex-row items-center justify-between space-y-0">
                <div class="space-y-1">
                  <CardTitle>Agent-Verfügbarkeit</CardTitle>
                  <CardDescription>Letzte 14 Tage · 348 Agents gesamt</CardDescription>
                </div>
                <div class="flex items-center gap-1">
                  <Badge variant="outline" class="font-mono">online</Badge>
                  <Badge variant="outline" class="font-mono">offline</Badge>
                </div>
              </CardHeader>
              <CardContent>
                <div class="flex h-[240px] items-end gap-1.5">
                  <div
                    v-for="(b, i) in bars"
                    :key="i"
                    class="flex flex-1 flex-col items-center gap-1.5"
                  >
                    <div class="flex h-full w-full items-end gap-0.5">
                      <div
                        class="w-full rounded-t-sm bg-emerald-500/80 transition-all"
                        :style="{ height: `${b.online}%` }"
                      />
                      <div
                        class="w-full rounded-t-sm bg-zinc-300 dark:bg-zinc-700"
                        :style="{ height: `${b.offline}%` }"
                      />
                    </div>
                    <span class="font-mono text-[10px] text-muted-foreground">{{ b.day }}</span>
                  </div>
                </div>
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle>Letzte Aktivitäten</CardTitle>
                <CardDescription>Audit · Echtzeit</CardDescription>
              </CardHeader>
              <CardContent class="space-y-4">
                <div v-for="entry in activity" :key="entry.id" class="flex gap-3">
                  <div
                    :class="[ 'mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-md', entry.bg, ]"
                  >
                    <component :is="entry.icon" class="h-3.5 w-3.5" :class="entry.fg" />
                  </div>
                  <div class="min-w-0 flex-1 space-y-0.5">
                    <p class="truncate text-sm">
                      <span class="font-medium">{{ entry.actor }}</span>
                      <span class="text-muted-foreground"> {{ entry.action }} </span>
                      <span class="font-medium">{{ entry.target }}</span>
                    </p>
                    <p class="font-mono text-xs text-muted-foreground">{{ entry.time }}</p>
                  </div>
                </div>
              </CardContent>
            </Card>
          </section>

                                                   
          <section>
            <Card>
              <CardHeader>
                <CardTitle>Design-System Status-Badges</CardTitle>
                <CardDescription>Komponenten-Inventar · shadcn-vue new-york + QDT brand</CardDescription>
              </CardHeader>
              <CardContent class="flex flex-wrap gap-2">
                <Badge variant="default">default</Badge>
                <Badge variant="secondary">secondary</Badge>
                <Badge variant="outline">outline</Badge>
                <Badge variant="destructive">destructive</Badge>
                <Badge variant="success">success</Badge>
                <Badge variant="warning">warning</Badge>
                <Badge variant="info">info</Badge>
                <Badge variant="brand">brand</Badge>
              </CardContent>
            </Card>
          </section>
        </main>
      </q-page>
    </q-page-container>
  </q-layout>
</template>

<script setup lang="ts">
import { computed } from "vue";
import {
  Search,
  Sun,
  Moon,
  Plus,
  RefreshCcw,
  User,
  Settings,
  LogOut,
  ArrowUpRight,
  ArrowDownRight,
  Server,
  ShieldCheck,
  Activity,
  Bell,
} from "lucide-vue-next";

import Card from "@/components/ui/Card.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import CardTitle from "@/components/ui/CardTitle.vue";
import CardDescription from "@/components/ui/CardDescription.vue";
import CardContent from "@/components/ui/CardContent.vue";
import Button from "@/components/ui/Button.vue";
import Badge from "@/components/ui/Badge.vue";
import Avatar from "@/components/ui/Avatar.vue";
import Separator from "@/components/ui/Separator.vue";
import DropdownMenu from "@/components/ui/DropdownMenu.vue";

import { useTheme } from "@/composables/useTheme";

const theme = useTheme();

const morning = computed(() => {
  const h = new Date().getHours();
  if (h < 6) return "nacht";
  if (h < 11) return "morgen";
  if (h < 14) return "mittag";
  if (h < 18) return "nachmittag";
  return "abend";
});

const kpis = [
  {
    label: "Agents online",
    value: "312 / 348",
    trend: "+2.4%",
    icon: Server,
    bg: "bg-emerald-500/15",
    fg: "text-emerald-600 dark:text-emerald-400",
  },
  {
    label: "Checks bestanden",
    value: "99.2%",
    trend: "+0.1%",
    icon: ShieldCheck,
    bg: "bg-sky-500/15",
    fg: "text-sky-600 dark:text-sky-400",
  },
  {
    label: "Offene Alerts",
    value: "17",
    trend: "-12%",
    icon: Bell,
    bg: "bg-amber-500/15",
    fg: "text-amber-600 dark:text-amber-400",
  },
  {
    label: "Patches ausstehend",
    value: "48",
    trend: "+6%",
    icon: Activity,
    bg: "bg-violet-500/15",
    fg: "text-violet-600 dark:text-violet-400",
  },
];

const bars = [
  { day: "Mo", online: 78, offline: 22 },
  { day: "Di", online: 84, offline: 16 },
  { day: "Mi", online: 72, offline: 28 },
  { day: "Do", online: 88, offline: 12 },
  { day: "Fr", online: 91, offline: 9 },
  { day: "Sa", online: 76, offline: 24 },
  { day: "So", online: 68, offline: 32 },
  { day: "Mo", online: 82, offline: 18 },
  { day: "Di", online: 87, offline: 13 },
  { day: "Mi", online: 92, offline: 8 },
  { day: "Do", online: 89, offline: 11 },
  { day: "Fr", online: 95, offline: 5 },
  { day: "Sa", online: 81, offline: 19 },
  { day: "So", online: 74, offline: 26 },
];

const activity = [
  {
    id: 1,
    actor: "admin",
    action: "deployte auf",
    target: "WS-FIN-04",
    time: "vor 12s",
    icon: Server,
    bg: "bg-emerald-500/15",
    fg: "text-emerald-600 dark:text-emerald-400",
  },
  {
    id: 2,
    actor: "system",
    action: "löste Alert auf",
    target: "CPU > 90% · SRV-DC01",
    time: "vor 4m",
    icon: ShieldCheck,
    bg: "bg-sky-500/15",
    fg: "text-sky-600 dark:text-sky-400",
  },
  {
    id: 3,
    actor: "j.doerr",
    action: "schedulete",
    target: "Windows-Patchjob",
    time: "vor 11m",
    icon: Activity,
    bg: "bg-violet-500/15",
    fg: "text-violet-600 dark:text-violet-400",
  },
];
</script>

<style lang="sass" scoped>
.modern-shell
  background: var(--background)
  color: var(--foreground)
  font-family: var(--font-sans)
</style>