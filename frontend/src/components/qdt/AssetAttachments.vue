<template>
  <section class="space-y-6">
    <!-- Header -->
    <div class="flex items-center gap-3">
      <div
        class="flex h-9 w-9 items-center justify-center rounded-md bg-brand/15 text-brand"
      >
        <Lock class="h-4 w-4" />
      </div>
      <div class="min-w-0 flex-1">
        <h3 class="text-base font-semibold tracking-tight">Dokumente &amp; Bilder</h3>
        <p class="text-xs text-muted-foreground">
          Dateiinhalte und Dateinamen werden verschlüsselt gespeichert.
        </p>
      </div>
      <Button
        variant="ghost"
        size="icon"
        aria-label="Anhänge neu laden"
        :disabled="loading"
        @click="load"
      >
        <RefreshCw :class="['h-4 w-4', loading && 'animate-spin']" />
      </Button>
    </div>

    <!-- Error -->
    <div
      v-if="error"
      class="rounded-md border border-destructive/50 bg-destructive/10 p-3 text-sm text-destructive"
      role="alert"
    >
      <AlertCircle class="mr-2 inline h-4 w-4" />
      {{ error }}
    </div>

    <!-- Upload -->
    <div v-if="canManage" class="flex flex-col gap-2 sm:flex-row sm:items-start">
      <div class="relative flex-1">
        <input
          type="file"
          :disabled="busy"
          accept=".pdf,.png,.jpg,.jpeg,.webp,.gif,.txt,.csv,.doc,.docx,.xls,.xlsx,.ppt,.pptx,.odt,.ods,.odp"
          class="h-9 w-full rounded-md border border-input bg-background px-3 py-1.5 text-sm shadow-xs file:mr-3 file:border-0 file:bg-transparent file:text-sm file:font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background disabled:cursor-not-allowed disabled:opacity-50"
          @change="onFileChange"
        />
      </div>
      <Button
        variant="brand"
        size="sm"
        :disabled="!file || busy"
        @click="upload"
      >
        <Loader2 v-if="busy" class="h-4 w-4 animate-spin" />
        <Upload v-else class="h-4 w-4" />
        Hochladen
      </Button>
    </div>
    <p class="text-xs text-muted-foreground">
      Bis zu 50 Dateien mit jeweils 10 MiB. Zugriff erhalten nur Benutzer mit
      Zugriff auf diese Geräteakte.
    </p>

    <!-- Loading -->
    <Progress v-if="loading" :model-value="50" class="w-full" />

    <!-- File list -->
    <Card v-if="files.length">
      <CardContent class="divide-y divide-border p-0">
        <div
          v-for="item in files"
          :key="item.id"
          class="flex items-center gap-3 px-4 py-3"
        >
          <div
            class="flex h-8 w-8 shrink-0 items-center justify-center rounded-md bg-secondary text-muted-foreground"
          >
            <Image v-if="isImage(item.name)" class="h-4 w-4" />
            <FileText v-else class="h-4 w-4" />
          </div>

          <div class="min-w-0 flex-1">
            <p class="break-all text-sm font-medium">{{ item.name }}</p>
            <p class="font-mono text-xs text-muted-foreground">
              {{ formatSize(item.size) }} ·
              {{ formatDate(item.uploaded_at) }}
            </p>
          </div>

          <div class="flex items-center gap-1">
            <Button
              variant="ghost"
              size="icon"
              :aria-label="`${item.name} herunterladen`"
              :disabled="busy"
              @click="download(item)"
            >
              <Download class="h-4 w-4" />
            </Button>
            <Button
              v-if="canManage"
              variant="ghost"
              size="icon"
              class="text-destructive hover:text-destructive"
              :aria-label="`${item.name} löschen`"
              :disabled="busy"
              @click="remove(item)"
            >
              <Trash2 class="h-4 w-4" />
            </Button>
          </div>
        </div>
      </CardContent>
    </Card>

    <!-- Empty -->
    <div v-else-if="!loading" class="rounded-lg border border-dashed border-border p-12 text-center">
      <FolderOpen class="mx-auto mb-3 h-10 w-10 text-muted-foreground" />
      <p class="text-sm font-medium">Noch keine Dokumente oder Bilder hinterlegt.</p>
      <p class="mt-1 text-xs text-muted-foreground">
        Zum Beispiel Rechnungen, Wartungsnachweise oder Gerätefotos.
      </p>
    </div>
  </section>
</template>

<script setup lang="ts">
import { ref, onMounted } from "vue";
import axios from "axios";
import { useQuasar } from "quasar";
import {
  Lock,
  RefreshCw,
  AlertCircle,
  Upload,
  Loader2,
  Image,
  FileText,
  Download,
  Trash2,
  FolderOpen,
} from "lucide-vue-next";

import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import Button from "@/components/ui/Button.vue";
import Progress from "@/components/ui/Progress.vue";

const props = defineProps({
  assetId: { type: Number, required: true },
  canManage: Boolean,
});
const emit = defineEmits<{
  loaded: [files: Attachment[]];
}>();

interface Attachment {
  id: number;
  name: string;
  size: number;
  uploaded_at: string;
}

const $q = useQuasar();
const files = ref<Attachment[]>([]);
const file = ref<File | null>(null);
const error = ref("");
const loading = ref(false);
const busy = ref(false);

const base = `/qdt_inventory/assets/${props.assetId}/attachments/`;

function isImage(name: string): boolean {
  return /\.(png|jpe?g|webp|gif)$/i.test(name);
}

function formatSize(bytes: number): string {
  return `${(bytes / 1024).toLocaleString("de-DE", {
    maximumFractionDigits: 1,
  })} KiB`;
}

function formatDate(iso: string): string {
  return new Date(iso).toLocaleString("de-DE");
}

function failure(e: unknown) {
  const err = e as { response?: { data?: unknown } };
  if (typeof err.response?.data === "string") {
    error.value = err.response.data;
  } else {
    const detail = (err.response?.data as { detail?: string })?.detail;
    error.value =
      detail ||
      "Die Aktion konnte nicht abgeschlossen werden. Bitte erneut versuchen.";
  }
}

function onFileChange(event: Event) {
  const target = event.target as HTMLInputElement;
  const selected = target.files?.[0] ?? null;
  if (selected && selected.size > 10 * 1024 * 1024) {
    error.value = "Die Datei darf maximal 10 MiB groß sein.";
    file.value = null;
    target.value = "";
    return;
  }
  file.value = selected;
}

async function load() {
  loading.value = true;
  error.value = "";
  try {
    files.value = (await axios.get<Attachment[]>(base)).data;
    emit("loaded", files.value);
  } catch (e) {
    failure(e);
  } finally {
    loading.value = false;
  }
}

async function upload() {
  if (!file.value) return;
  busy.value = true;
  error.value = "";
  try {
    const data = new FormData();
    data.append("file", file.value);
    await axios.post(base, data);
    file.value = null;
    await load();
  } catch (e) {
    failure(e);
  } finally {
    busy.value = false;
  }
}

async function download(item: Attachment) {
  busy.value = true;
  error.value = "";
  try {
    const { data } = await axios.get<Blob>(`${base}${item.id}/`, {
      responseType: "blob",
    });
    const url = URL.createObjectURL(data);
    const link = document.createElement("a");
    link.href = url;
    link.download = item.name;
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (e) {
    failure(e);
  } finally {
    busy.value = false;
  }
}

function remove(item: Attachment) {
  $q.dialog({
    title: "Anhang löschen",
    message: `${item.name} dauerhaft entfernen?`,
    cancel: { label: "Abbrechen", flat: true },
    ok: { label: "Löschen", color: "negative" },
  }).onOk(async () => {
    busy.value = true;
    error.value = "";
    try {
      await axios.delete(`${base}${item.id}/`);
      await load();
    } catch (e) {
      failure(e);
    } finally {
      busy.value = false;
    }
  });
}

onMounted(load);
</script>