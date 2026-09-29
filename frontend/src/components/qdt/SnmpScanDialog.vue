<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="min-width: 620px">
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm">
        <span>Netzwerk nach SNMP-Geräten scannen</span>
        <div class="flex-1 min-w-0" />
        <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
      </div>

      <CardHeader class="gap-2">
        <q-select
          outlined
          dense
          emit-value
          map-options
          v-model="form.site"
          :options="siteOptions"
          label="Standort (der Probe-Agent scannt von dort)"
          :rules="[(val) => !!val || 'Standort ist erforderlich']"
        />
        <div class="row gap-2">
          <div class="col-6">
            <q-input
              outlined
              dense
              v-model="form.cidr"
              label="Subnetz (CIDR)"
              placeholder="192.168.10.0/24"
              hint="Maximal /22"
            />
          </div>
          <div class="col-3">
            <q-input outlined dense v-model="form.community" label="Community" />
          </div>
          <div class="col-3">
            <q-input outlined dense type="number" v-model.number="form.port" label="Port" />
          </div>
        </div>
        <UiButton variant="outline" class="full-width" :loading="scanning" :disable="!form.site || !form.cidr" @click="scan"><Radar class="h-4 w-4" />Scan starten</UiButton>
      </CardHeader>

      <Separator v-if="results.length || scanned" />

      <CardContent v-if="results.length">
        <div class="text-caption text-grey-7 mb-2">
          {{ results.length }} Gerät(e) antworten — zum Übernehmen anklicken:
        </div>
        <q-markup-table dense flat bordered>
          <thead>
            <tr>
              <th class="text-left">IP</th>
              <th class="text-left">Beschreibung</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="r in results"
              :key="r.ip"
              class="cursor-pointer"
              @click="pick(r)"
            >
              <td>{{ r.ip }}</td>
              <td>{{ r.sys_name || r.sys_descr || "–" }}</td>
            </tr>
          </tbody>
        </q-markup-table>
      </CardContent>

      <CardFooter v-else-if="scanned" class="text-grey-6">
        Kein Gerät im Subnetz hat auf SNMP geantwortet. Stimmen Community und
        Netzbereich, und ist SNMP auf den Geräten aktiv?
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script setup>
import { ref, onMounted } from "vue";
import { useDialogPluginComponent } from "quasar";
import { useSiteDropdown } from "@/composables/clients";
import { scanSnmpSubnet } from "@/api/qdtSnmp";
import { notifyError } from "@/utils/notify";
import Separator from "@/components/ui/Separator.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

const props = defineProps({ site: { type: Number, default: null } });

defineEmits([...useDialogPluginComponent.emits]);
const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

const { siteOptions, getSiteOptions } = useSiteDropdown();

const form = ref({
  site: props.site,
  cidr: "",
  community: "public",
  port: 161,
});
const results = ref([]);
const scanning = ref(false);
const scanned = ref(false);

async function scan() {
  scanning.value = true;
  scanned.value = false;
  try {
    results.value = await scanSnmpSubnet(form.value);
    scanned.value = true;
  } catch (e) {
    notifyError(e.response?.data ?? "Scan fehlgeschlagen");
  }
  scanning.value = false;
}

function pick(result) {
  onDialogOK({ site: form.value.site, ip: result.ip, sys_descr: result.sys_descr });
}

onMounted(getSiteOptions);
</script>
