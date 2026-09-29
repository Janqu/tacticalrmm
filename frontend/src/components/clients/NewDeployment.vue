<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card style="width: 40vw">
      <q-bar>
        Add Deployment
        <q-space />
        <Tooltip>
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <CardHeader>
        <tactical-dropdown
          :rules="[(val) => !!val || '*Required']"
          outlined
          label="Site"
          v-model="state.site"
          :options="siteOptions"
          mapOptions
          filterable
        />
      </CardHeader>
      <CardContent>
        <div class="q-pl-sm">Agent Type</div>
        <q-radio
          v-model="state.agenttype"
          val="server"
          label="Server"
          @update:model-value="power = false"
        />
        <q-radio
          v-model="state.agenttype"
          val="workstation"
          label="Workstation"
        />
      </CardContent>
      <CardContent>
        <q-input
          type="datetime-local"
          dense
          label="Expiry"
          stack-label
          filled
          v-model="state.expires"
        />
      </CardContent>
      <CardContent class="q-gutter-sm">
        <q-checkbox v-model="state.rdp" dense label="Enable RDP" />
        <q-checkbox v-model="state.ping" dense label="Enable Ping" />
        <q-checkbox
          v-model="state.power"
          dense
          v-show="state.agenttype === 'workstation'"
          label="Disable sleep/hibernate"
        />
      </CardContent>
      <CardFooter>
        <div class="q-pl-sm">Arch</div>
        <q-radio v-model="state.goarch" :val="GOARCH_AMD64" label="64 bit" />
        <q-radio v-model="state.goarch" :val="GOARCH_i386" label="32 bit" />
      </CardFooter>
      <CardFooter class="justify-end">
        <UiButton variant="ghost" v-close-popup>Cancel</UiButton>
        <UiButton variant="ghost" :loading="loading" @click="submit">Create</UiButton>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { ref } from "vue";
import { useDialogPluginComponent, date } from "quasar";
import { useSiteDropdown } from "@/composables/clients";
import { saveDeployment } from "@/api/clients";
import { notifySuccess } from "@/utils/notify";
import {
  formatDateInputField,
  formatDateStringwithTimezone,
} from "@/utils/format";
import { GOARCH_AMD64, GOARCH_i386 } from "@/constants/constants";

// ui imports
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";
export default {
  name: "NewDeployment",
  components: {



    UiButton,


    CardHeader, CardContent, CardFooter,

    Card,
    TacticalDropdown,
  
    Tooltip,},
  emits: [...useDialogPluginComponent.emits],
  setup() {
    // setup quasar dialog
    const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

    // setup site dropdown
    const { siteOptions } = useSiteDropdown(true);

    // add deployment logic
    const state = ref({
      site: null,
      expires: formatDateInputField(date.addToDate(Date.now(), { days: 30 })),
      agenttype: "server",
      power: false,
      rdp: false,
      ping: false,
      goarch: GOARCH_AMD64,
    });

    const loading = ref(false);

    async function submit() {
      loading.value = true;

      const data = {
        ...state.value,
      };

      if (data.expires)
        data.expires = formatDateStringwithTimezone(data.expires);

      try {
        const result = await saveDeployment(data);
        notifySuccess(result);
        onDialogOK();
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    return {
      // reactive data
      state,
      loading,
      siteOptions,

      // methods
      submit,

      // quasar dialog
      dialogRef,
      onDialogHide,

      // constants
      GOARCH_AMD64,
      GOARCH_i386,
    };
  },
};
</script>
