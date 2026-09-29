<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="width: 60vw">
      <q-bar>
        {{ title }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <q-form @submit.prevent="submitForm">
        <CardHeader>
          <span v-if="!APIKey">API Key will be generated on save</span>
        </CardHeader>
          <!-- name -->       <CardContent>
          <q-input
            label="Name"
            outlined
            dense
            v-model="localKey.name"
            :rules="[(val) => !!val || '*Required']"
          />
        </CardContent>

          <!-- user -->       <CardContent>
          <tactical-dropdown
            outlined
            v-model="localKey.user"
            label="User"
            :options="userOptions"
            mapOptions
            filterable
          />
        </CardContent>

          <!-- key -->       <CardContent v-if="APIKey">
          <q-input readonly label="Key" outlined dense v-model="localKey.key" />
        </CardContent>

          <!-- expiration -->       <CardFooter>
          <q-input
            type="datetime-local"
            dense
            label="Key Expiration (Not required)"
            stack-label
            filled
            v-model="localKey.expiration"
          />
        </CardFooter>

        <CardFooter class="justify-end">
          <UiButton variant="ghost" v-close-popup>Cancel</UiButton>
          <UiButton variant="ghost" type="submit" :loading="loading">Submit</UiButton>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { ref, computed } from "vue";
import { useDialogPluginComponent } from "quasar";
import { saveAPIKey, editAPIKey } from "@/api/accounts";
import { useUserDropdown } from "@/composables/accounts";
import { notifySuccess } from "@/utils/notify";
import {
  formatDateInputField,
  formatDateStringwithTimezone,
} from "@/utils/format";

// ui imports
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

export default {
  components: {


 UiButton,

 CardHeader, CardContent, CardFooter,
 Card, TacticalDropdown ,
    Tooltip,},
  name: "APIKeysForm",
  emits: [...useDialogPluginComponent.emits],
  props: { APIKey: Object },
  setup(props) {
    // setup quasar plugins
    const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

    // setup dropdowns
    const { userOptions } = useUserDropdown(true);

    // setup api key form logic
    const key = props.APIKey
      ? ref(Object.assign({}, props.APIKey))
      : ref({ name: "", expiration: null });
    const loading = ref(false);

    // remove Z from date string
    if (props.APIKey) {
      key.value.expiration = formatDateInputField(key.value.expiration);
    }

    const title = computed(() =>
      props.APIKey ? "Edit API Key" : "Add API Key"
    );

    async function submitForm() {
      loading.value = true;

      const data = {
        ...key.value,
      };

      // convert date to local timezone if exists
      if (data.expiration)
        data.expiration = formatDateStringwithTimezone(data.expiration);

      try {
        const result = props.APIKey
          ? await editAPIKey(data.id, data)
          : await saveAPIKey(data);
        onDialogOK();
        notifySuccess(result);
        loading.value = false;
      } catch (e) {
        loading.value = false;
      }
    }
    return {
      // reactive data
      localKey: key,
      loading,
      userOptions,

      // computed
      title,

      // methods
      submitForm,

      // quasar dialog
      dialogRef,
      onDialogHide,
      onDialogOK,
    };
  },
};
</script>
