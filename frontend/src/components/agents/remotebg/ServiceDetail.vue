<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card style="width: 600px; max-width: 80vw">
      <q-bar>
        Service Details - {{ service.display_name }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>

      <CardHeader>
        <div class="row">
          <div class="col-3">Service name:</div>
          <div class="col-9">{{ service.name }}</div>
        </div>
        <br />
        <div class="row">
          <div class="col-3">Display name:</div>
          <div class="col-9">{{ service.display_name }}</div>
        </div>
        <br />
        <div class="row">
          <div class="col-3">Description:</div>
          <div class="col-9">
            <q-field outlined :color="$q.dark.isActive ? 'white' : 'black'">{{
              service.description
            }}</q-field>
          </div>
        </div>
        <br />
        <div class="row">
          <div class="col-3">Path:</div>
          <div class="col-9">
            <code>{{ service.binpath }}</code>
          </div>
        </div>
        <br />
        <br />
        <div class="row">
          <div class="col-3">Startup type:</div>
          <div class="col-5">
            <q-select
              dense
              options-dense
              outlined
              v-model="startupType"
              :options="startupOptions"
              map-options
              emit-value
            />
          </div>
        </div>
      </CardHeader>
      <q-separator />
      <CardFooter>
        <div class="row">
          <div class="col-3">Service status:</div>
          <div class="col-9">{{ service.status }}</div>
        </div>
        <br />
        <div class="row">
          <q-btn-group color="primary" push>
            <UiButton variant="default" @click="sendServiceAction(service, 'start')">Start</UiButton>
            <UiButton variant="default" @click="sendServiceAction(service, 'stop')">Stop</UiButton>
            <UiButton variant="default" @click="sendServiceAction(service, 'restart')">Restart</UiButton>
          </q-btn-group>
        </div>
      </CardFooter>
      <q-separator />
      <CardFooter class="justify-end">
        <UiButton variant="ghost" v-close-popup>Cancel</UiButton>
        <UiButton variant="ghost" :loading="loading" :disable="!startupTypeEdited" @click="editServiceStartup">Save</UiButton>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { ref, computed, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useDialogPluginComponent } from "quasar";
import {
  editAgentServiceStartType,
  sendAgentServiceAction,
} from "@/api/services";
import { notifySuccess } from "@/utils/notify";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

// static data
const startupOptions = [
  {
    label: "Automatic (Delayed Start)",
    value: "autodelay",
  },
  {
    label: "Automatic",
    value: "automatic",
  },
  {
    label: "Manual",
    value: "manual",
  },
  {
    label: "Disabled",
    value: "disabled",
  },
];
export default {
  components: {


 UiButton,

 CardHeader, CardFooter,
 Card, Tooltip },
  name: "ServiceDetail",
  emits: [...useDialogPluginComponent.emits],
  props: {
    service: !Object,
    agent_id: !String,
  },
  setup(props) {
    // setup quasar dialog plugin
    const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

    // services detail
    const startupType = ref("");
    const loading = ref(false);

    const startupTypeEdited = computed(() => {
      if (
        props.service.start_type.toLowerCase() === "automatic" &&
        props.service.autodelay
      )
        return startupType.value !== "autodelay";
      else return props.service.start_type.toLowerCase() !== startupType.value;
    });

    async function sendServiceAction(service, action) {
      loading.value = true;
      try {
        const result = await sendAgentServiceAction(
          props.agent_id,
          service.name,
          { sv_action: action }
        );
        notifySuccess(result);
        onDialogOK();
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    async function editServiceStartup() {
      const data = {
        startType:
          startupType.value === "automatic" ? "auto" : startupType.value,
      };

      loading.value = true;
      try {
        const result = await editAgentServiceStartType(
          props.agent_id,
          props.service.name,
          data
        );
        notifySuccess(result);
        onDialogOK();
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    onMounted(() => {
      if (
        props.service.start_type.toLowerCase() === "automatic" &&
        props.service.autodelay
      )
        startupType.value = "autodelay";
      else startupType.value = props.service.start_type.toLowerCase();
    });

    return {
      // reactive data
      startupType,
      loading,
      startupTypeEdited,

      // non-reactive data
      startupOptions,

      // methods
      sendServiceAction,
      editServiceStartup,

      // quasar dialog
      dialogRef,
      onDialogHide,
    };
  },
};
</script>
