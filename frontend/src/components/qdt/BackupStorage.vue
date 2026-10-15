<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin qdt-backup-storage">
      <div class="flex items-center gap-2 border-b bg-muted/40 px-3 py-2">
        <HardDrive class="h-4 w-4" />
        <span class="text-sm font-semibold">QDT · Backup S3 Speicher</span>
        <div class="flex-1"></div>
        <UiButton variant="ghost" size="icon" aria-label="close" @click="onDialogHide"><X class="h-4 w-4" /></UiButton>
      </div>

      <div v-if="loading" class="h-1 w-full overflow-hidden bg-muted" role="status" aria-label="Wird geladen">
        <div class="h-full w-1/3 animate-pulse bg-primary"></div>
      </div>

      <form @submit.prevent="save">
        <CardContent class="space-y-3">
          <p class="rounded-md border bg-muted/30 p-3 text-xs text-muted-foreground">
            Agenten verbinden sich nur mit diesem RMM-Server. S3-Zugangsdaten bleiben serverseitig.
          </p>
          <label class="space-y-1 text-sm"><span>Endpoint</span><Input v-model.trim="settings.endpoint" placeholder="https://s3.example.com" /></label>
          <div class="grid gap-3 md:grid-cols-2">
            <div>
              <label class="space-y-1 text-sm"><span>Region</span><Input v-model.trim="settings.region" placeholder="eu-central-1" /></label>
            </div>
            <div>
              <label class="space-y-1 text-sm"><span>Bucket</span><Input v-model.trim="settings.bucket" /></label>
            </div>
          </div>
          <label class="space-y-1 text-sm"><span>Prefix</span><Input v-model.trim="settings.prefix" placeholder="rmm-backups" /></label>
          <label class="space-y-1 text-sm"><span>Access Key</span><Input v-model.trim="settings.access_key" /></label>
          <label class="space-y-1 text-sm">
            <span>{{ secretLabel }}</span>
            <Input v-model="settings.secret_key" type="password" autocomplete="new-password" />
          </label>

          <Separator />

          <section class="space-y-2 rounded-md border p-3 text-sm" aria-label="Löschschutz prüfen">
            <UiButton variant="outline" type="button" :disabled="checkingProtection" @click="checkProtection">Löschschutz-Konfiguration prüfen</UiButton>
            <p class="text-xs text-muted-foreground">Prüft ausschließlich das gespeicherte S3-Ziel. Ungespeicherte Änderungen werden nicht verwendet.</p>
            <div v-if="protection" role="status" class="border-l-4 pl-3" :style="{ borderColor: protection.state === 'configured' ? '#0ea5e9' : '#eab308' }">
              <strong>{{ protection.state === 'configured' ? 'Aufbewahrungsregel konfiguriert' : 'Löschschutz nicht nachgewiesen' }}</strong>
              <p v-if="protection.mode">{{ protection.mode }} · {{ protection.days ? protection.days + ' Tage' : protection.years + ' Jahre' }}</p>
              <p class="text-xs">{{ protection.message }}</p>
            </div>
          </section>

          <div class="qdt-backup-stats grid grid-cols-2 gap-3 md:grid-cols-4">
            <div>
              <div class="text-xs text-muted-foreground">Profile</div>
              <div class="text-lg font-semibold">{{ stats.profiles || 0 }}</div>
            </div>
            <div>
              <div class="text-xs text-muted-foreground">Runs</div>
              <div class="text-lg font-semibold">{{ stats.runs || 0 }}</div>
            </div>
            <div>
              <div class="text-xs text-muted-foreground">Blobs</div>
              <div class="text-lg font-semibold">{{ stats.blobs || 0 }}</div>
            </div>
            <div>
              <div class="text-xs text-muted-foreground">Lokal</div>
              <div class="text-lg font-semibold">{{ bytes(stats.total_bytes) }}</div>
            </div>
          </div>
        </CardContent>

        <Separator />

        <CardFooter class="flex items-center gap-2">
          <Badge :variant="settings.enabled ? 'success' : 'secondary'">
            {{ settings.enabled ? "Aktiv" : "Inaktiv" }}
          </Badge>
          <div class="flex-1"></div>
          <UiButton variant="ghost" type="button" :disabled="testing" @click="testConnection">
            <CheckCircle class="h-4 w-4" />
            Testen
          </UiButton>
          <UiButton variant="ghost" type="button" :disabled="pruning" @click="pruneRetention">
            <Trash2 class="h-4 w-4" />
            Retention
          </UiButton>
          <UiButton variant="ghost" type="button" @click="onDialogHide">Abbrechen</UiButton>
          <UiButton type="submit" :disabled="saving">
            <Save class="h-4 w-4" />
            Speichern
          </UiButton>
        </CardFooter>
      </form>
    </Card>
  </q-dialog>
</template>

<script>
import { computed, onMounted, ref } from "vue";
import { useDialogPluginComponent, useQuasar } from "quasar";
import { CheckCircle, HardDrive, Save, Trash2, X } from "lucide-vue-next";
import { fetchBackupProtection, fetchBackupS3Settings, fetchBackupStorageStats, pruneBackupRetention, saveBackupS3Settings, testBackupS3Settings } from "@/api/qdtBackup";
import { notifySuccess } from "@/utils/notify";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import UiButton from "@/components/ui/Button.vue";
import Badge from "@/components/ui/Badge.vue";
import Input from "@/components/ui/Input.vue";
import Separator from "@/components/ui/Separator.vue";

export default {
  name: "BackupStorage",
  components: { Badge, Card, CardContent, CardFooter, CheckCircle, HardDrive, Input, Save, Separator, Trash2, UiButton, X },
  emits: [...useDialogPluginComponent.emits],
  setup() {
    const $q = useQuasar();
    const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();
    const loading = ref(false);
    const pruning = ref(false);
    const saving = ref(false);
    const testing = ref(false);
    const checkingProtection = ref(false), protection = ref(null);
    async function checkProtection() {
      checkingProtection.value = true;
      protection.value = null;
      try { protection.value = await fetchBackupProtection(); }
      catch { protection.value = { state: "unknown", message: "Schutzprüfung nicht erreichbar. Es liegt kein aktueller Nachweis vor." }; }
      finally { checkingProtection.value = false; }
    }
    const stats = ref({});
    const settings = ref({
      endpoint: "",
      region: "",
      bucket: "",
      prefix: "",
      access_key: "",
      secret_key: "",
      secret_key_set: false,
      enabled: false,
    });
    const secretLabel = computed(() =>
      settings.value.secret_key_set ? "Secret Key (leer lassen = behalten)" : "Secret Key",
    );

    async function load() {
      loading.value = true;
      try {
        settings.value = { ...settings.value, ...(await fetchBackupS3Settings()), secret_key: "" };
        stats.value = await fetchBackupStorageStats();
      } finally {
        loading.value = false;
      }
    }

    async function save() {
      saving.value = true;
      try {
        settings.value = await saveBackupS3Settings(settings.value);
        settings.value.secret_key = "";
        notifySuccess("Backup-Speicher gespeichert");
        onDialogOK();
      } finally {
        saving.value = false;
      }
    }

    async function testConnection() {
      testing.value = true;
      try {
        await testBackupS3Settings(settings.value);
        notifySuccess("S3-Verbindung erfolgreich getestet");
      } finally {
        testing.value = false;
      }
    }

    async function pruneRetention() {
      pruning.value = true;
      try {
        const preview = await pruneBackupRetention({ dry_run: true });
        if (!preview.eligible) {
          notifySuccess("Keine alten Backup-Runs zum Löschen");
          return;
        }
        $q.dialog({
          title: "Retention ausführen?",
          message: `${preview.eligible} alte Backup-Runs werden gelöscht.`,
          cancel: true,
          ok: { label: "Löschen", color: "negative" },
        }).onOk(async () => {
          const result = await pruneBackupRetention({ dry_run: false });
          notifySuccess(`${result.deleted} Backup-Runs gelöscht`);
          stats.value = await fetchBackupStorageStats();
        });
      } finally {
        pruning.value = false;
      }
    }

    function bytes(value) {
      const n = Number(value || 0);
      if (n < 1024) return `${n} B`;
      if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KiB`;
      if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MiB`;
      return `${(n / 1024 / 1024 / 1024).toFixed(1)} GiB`;
    }

    onMounted(load);
    return { bytes, dialogRef, loading, onDialogHide, pruneRetention, pruning, save, saving, secretLabel, settings, stats, testConnection, testing, checkProtection, checkingProtection, protection };
  },
};
</script>

<style scoped>
.qdt-backup-storage {
  width: min(720px, 92vw);
}

.qdt-backup-stats {
  min-height: 72px;
}
</style>
