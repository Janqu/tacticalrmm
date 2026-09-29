<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="min-width: 40vw">
      <q-bar>
        Reset Agent Patch Policy
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <CardHeader class="text-subtitle3">
        Reset the patch policies for agents in a specific client or site. You
        can also leave the client and site blank to reset the patch policy for
        all agents. (This might take a while)
      </CardHeader>

      <CardContent>
        <q-option-group
          v-model="target"
          :options="targetOptions"
          color="primary"
          inline
          dense
        />
      </CardContent>

      <q-form @submit="submit">
        <CardContent v-if="target == 'client'">
          <tactical-dropdown
            :rules="[(val) => !!val || '*Required']"
            label="Clients"
            mapOptions
            filterable
            clearable
            outlined
            v-model="state.client"
            :options="clientOptions"
          />
        </CardContent>
        <CardFooter v-if="target == 'site'">
          <tactical-dropdown
            :rules="[(val) => !!val || '*Required']"
            label="Sites"
            mapOptions
            filterable
            clearable
            outlined
            v-model="state.site"
            :options="siteOptions"
          />
        </CardFooter>
        <CardFooter class="justify-end">
          <UiButton variant="ghost" v-close-popup>Cancel</UiButton>
          <q-btn
            :loading="loading"
            flat
            dense
            push
            :label="
              target == 'all'
                ? 'Clear Policies for ALL Agents'
                : 'Clear Policies'
            "
            color="primary"
            type="submit"
          />
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { ref, watch } from "vue";
import { useDialogPluginComponent } from "quasar";
import { useClientDropdown, useSiteDropdown } from "@/composables/clients";
import { sendPatchPolicyReset } from "@/api/automation";
import { notifySuccess } from "@/utils/notify";

//ui imports
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

// static data
const targetOptions = [
  { label: "All", value: "all" },
  { label: "Client", value: "client" },
  { label: "Site", value: "site" },
];

export default {
  name: "ResetPatchPolicy",
  components: {



    UiButton,


    CardHeader, CardContent, CardFooter,

    Card,
    TacticalDropdown,
  
    Tooltip,},
  emits: [...useDialogPluginComponent.emits],
  setup() {
    // setup quasar dialog plugin
    const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

    // setup dropdowns
    const { client, clientOptions } = useClientDropdown(true);
    const { site, siteOptions } = useSiteDropdown(true);

    // reset patch policy logic
    const state = ref({
      client: client,
      site: site,
    });

    const target = ref("all");
    const loading = ref(false);

    watch(target, () => {
      state.value.client = null;
      state.value.site = null;
    });

    async function submit() {
      loading.value = true;
      try {
        const data = {};
        if (target.value === "client") data.client = state.value.client;
        else if (target.value === "site") data.site = state.value.site;

        const result = await sendPatchPolicyReset(data);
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
      target,
      loading,

      // non-reactive data
      targetOptions,
      clientOptions,
      siteOptions,

      // methods
      submit,

      // quasar dialog
      dialogRef,
      onDialogHide,
    };
  },
};
</script>
