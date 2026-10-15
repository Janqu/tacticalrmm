<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="width: 680px; max-width: 95vw">
      <q-bar>{{ check ? "Hardware-Prüfung bearbeiten" : "Hardware-Prüfung hinzufügen" }}<q-space /><q-btn flat round dense icon="close" aria-label="Schließen" v-close-popup /></q-bar>
      <q-form @submit.prevent="submit(onDialogOK)">
        <CardContent class="q-gutter-md scroll" style="max-height: 70vh">
          <q-select v-model="state.hardware_config.kind" :options="hardwareKinds" emit-value map-options outlined label="Prüfung" :disable="!!check" @update:model-value="chooseKind" />
          <p>{{ selected.hint }}</p>
          <div v-if="selected.unit" class="row q-col-gutter-md">
            <q-input class="col-6" v-model.number="state.hardware_config.warning" type="number" outlined :label="`Warnung (${selected.unit})`" :rules="[v => Number.isFinite(v) && v > 0 || 'Eine positive Zahl eingeben']" />
            <q-input class="col-6" v-model.number="state.hardware_config.critical" type="number" outlined :label="`Fehler (${selected.unit})`" :rules="[v => Number.isFinite(v) && v > state.hardware_config.warning && v <= (selected.unit === '°C' ? 150 : 100) || 'Muss über der Warnung und im gültigen Messbereich liegen']" />
            <q-input class="col-12" v-model.number="state.hardware_config.hysteresis" type="number" outlined :label="`Abstand zur Warnschwelle für Entwarnung (${selected.unit})`" :rules="[v => Number.isFinite(v) && v >= 0 && v < state.hardware_config.warning || 'Abstand muss unter der Warnschwelle liegen']" />
          </div>
          <q-input v-model.number="state.run_interval" type="number" outlined label="Prüfintervall (Sekunden)" :rules="[v => Number.isInteger(v) && v >= 60 && v <= 86400 || '60 bis 86400 Sekunden']" />
          <div class="row q-col-gutter-md">
            <q-select class="col-6" v-model="state.fails_b4_alert" :options="failOptions" outlined label="Fehlmessungen vor Alarm" />
            <q-select class="col-6" v-model="state.hardware_config.recovery_samples" :options="[1, 2, 3, 4, 5]" outlined label="Gesunde Messungen für Entwarnung" />
          </div>
          <q-toggle v-model="state.dashboard_alert" label="Im Alarm-Dashboard anzeigen" />
          <q-banner rounded class="bg-blue-1 text-dark">
            Matrix nutzt die aktivierten Kanäle des Geräts oder seiner Alarmvorlage. Warnung und Fehler sowie „Entwarnungen senden“ dort aktivieren.
          </q-banner>
          <p class="text-caption">Benötigt den Agenten mit Hardware-Prüfungen. Nicht unterstützte oder fehlende Sensoren melden „Nicht prüfbar“. Nur Prüfungen für tatsächlich vorhandene Hardware hinzufügen.</p>
        </CardContent>
        <CardFooter class="justify-end q-gutter-sm">
          <UiButton variant="ghost" v-close-popup>Abbrechen</UiButton>
          <UiButton type="submit" :loading="loading">Speichern</UiButton>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script setup>
import { computed } from "vue";
import { useDialogPluginComponent } from "quasar";
import { useCheckModal } from "@/composables/checks";
import { hardwareKinds, hardwareDefaults } from "@/utils/hardwareChecks";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import UiButton from "@/components/ui/Button.vue";

const props = defineProps({ check: Object, parent: Object });
defineEmits([...useDialogPluginComponent.emits]);
const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();
const { state, loading, submit, failOptions } = useCheckModal({
  editCheck: props.check ? { ...props.check, hardware_config: { ...props.check.hardware_config } } : undefined,
  initialState: { ...props.parent, check_type: "hardware", hardware_config: hardwareDefaults("smart"), run_interval: 300, fails_b4_alert: 2, dashboard_alert: true },
});
const selected = computed(() => hardwareKinds.find((item) => item.value === state.value.hardware_config.kind) || hardwareKinds[0]);
function chooseKind(kind) { state.value.hardware_config = hardwareDefaults(kind); }
</script>
