<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="width: 60vw">
      <q-bar>
        {{ !!site ? `Editing ${site.name}` : "Adding Site" }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <q-form @submit="submit">
        <CardHeader>
          <tactical-dropdown
            v-model="state.client"
            label="Client"
            :options="clientOptions"
            outlined
            mapOptions
            :rules="[(val) => !!val || 'Client is required']"
            filterable
          />
        </CardHeader>
        <CardContent>
          <q-input
            :rules="[(val) => !!val || 'Name is required']"
            outlined
            dense
            v-model="state.name"
            label="Name"
          />
        </CardContent>

        <div class="q-pl-sm text-h6" v-if="customFields.length > 0">
          Custom Fields
        </div>
        <CardFooter v-for="field in customFields" :key="field.id">
          <CustomField v-model="custom_fields[field.name]" :field="field" />
        </CardFooter>

        <CardFooter class="justify-end">
          <UiButton variant="ghost" v-close-popup>Cancel</UiButton>
          <UiButton variant="ghost" :loading="loading" type="submit">Save</UiButton>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { ref, onMounted } from "vue";
import { useQuasar, useDialogPluginComponent } from "quasar";
import { useClientDropdown } from "@/composables/clients";
import { fetchSite, saveSite, editSite } from "@/api/clients";
import { fetchCustomFields } from "@/api/core";
import { formatCustomFields } from "@/utils/format";
import { notifySuccess } from "@/utils/notify";

// ui imports
import CustomField from "@/components/ui/CustomField.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

export default {
  name: "SitesForm",
  emits: [...useDialogPluginComponent.emits],
  components: {



    UiButton,


    CardHeader, CardContent, CardFooter,

    Card,
    CustomField,
    TacticalDropdown,
  
    Tooltip,},
  props: {
    site: Object,
    client: Number,
  },
  setup(props) {
    // setup quasar dialog
    const $q = useQuasar();
    const { dialogRef, onDialogOK, onDialogHide } = useDialogPluginComponent();

    // setup dropdowns
    const { clientOptions } = useClientDropdown(true);

    // sites for logic
    const state = !!props.site
      ? ref(Object.assign({}, props.site))
      : ref({ client: props.client, name: "" });
    const custom_fields = ref({});
    const customFields = ref([]);
    const loading = ref(false);

    async function submit() {
      loading.value = true;
      const data = {
        site: state.value,
        custom_fields: formatCustomFields(
          customFields.value,
          custom_fields.value
        ),
      };
      try {
        const result = !!props.site
          ? await editSite(props.site.id, data)
          : await saveSite(data);
        notifySuccess(result);
        onDialogOK();
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    async function getSiteCustomFieldValues() {
      loading.value = true;
      const data = await fetchSite(props.site.id);

      for (let field of customFields.value) {
        const value = data.custom_fields.find(
          (value) => value.field === field.id
        );

        if (field.type === "multiple") {
          if (value) custom_fields.value[field.name] = value.value;
          else custom_fields.value[field.name] = [];
        } else if (field.type === "checkbox") {
          if (value) custom_fields.value[field.name] = value.value;
          else custom_fields.value[field.name] = false;
        } else {
          if (value) custom_fields.value[field.name] = value.value;
          else custom_fields.value[field.name] = "";
        }
      }
      loading.value = false;
    }

    onMounted(async () => {
      $q.loading.show();
      try {
        const fields = await fetchCustomFields({ model: "site" });
        customFields.value = fields.filter((field) => !field.hide_in_ui);
        if (props.site) getSiteCustomFieldValues();
      } catch (e) {
        console.error(e);
      }
      $q.loading.hide();
    });

    return {
      // reactive data
      state,
      loading,
      custom_fields,
      customFields,
      clientOptions,

      // methods
      submit,

      // quasar dialog
      dialogRef,
      onDialogHide,
    };
  },
};
</script>
