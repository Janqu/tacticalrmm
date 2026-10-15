<template>
  <Card class="q-dialog-plugin" style="width: 40vw">
    <q-bar>
      {{ !!client ? `Editing ${client.name}` : "Adding Client" }}
      <q-space />
      <Tooltip :content="&quot;Close&quot;">
        <template #trigger>
        <UiButton variant="ghost" size="icon" aria-label="close" @click="onDialogHide"><X class="h-4 w-4" /></UiButton>
        </template>
      </Tooltip>
    </q-bar>
    <form @submit.prevent="submit">
      <CardHeader>
        <q-input
          outlined
          dense
          v-model="state.name"
          label="Name"
          :rules="[(val) => (val && val.length > 0) || '*Required']"
        />
      </CardHeader>
      <CardContent v-if="!client">
        <q-input
          :rules="[(val) => !!val || '*Required']"
          outlined
          dense
          v-model="site.name"
          label="Default first site"
        />
      </CardContent>

      <div class="q-pl-sm text-h6" v-if="customFields.length > 0">
        Custom Fields
      </div>
      <CardFooter v-for="field in customFields" :key="field.id">
        <CustomField v-model="custom_fields[field.name]" :field="field" />
      </CardFooter>
      <CardFooter class="justify-end">
        <UiButton variant="ghost" type="button" @click="onDialogHide">Cancel</UiButton>
        <UiButton variant="ghost" :loading="loading" type="submit">Save</UiButton>
      </CardFooter>
    </form>
  </Card>
</template>

<script>
// composition imports
import { ref, onMounted } from "vue";
import { useDialogComponent } from "@/composables/dialog";
import { fetchClient, saveClient, editClient } from "@/api/clients";
import { fetchCustomFields } from "@/api/core";
import { formatCustomFields } from "@/utils/format";
import { notifySuccess } from "@/utils/notify";

// ui imports
import CustomField from "@/components/ui/CustomField.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

export default {
  name: "ClientsForm",
  emits: ["ok", "hide"],
  components: {



    UiButton,


    CardHeader, CardContent, CardFooter,

    Card,
    CustomField,
  
    Tooltip,},
  props: {
    client: Object,
  },
  setup(props) {
    // setup dialog
    const { onDialogOK, onDialogHide } = useDialogComponent();

    // clients form logic
    const state = !!props.client
      ? ref(Object.assign({}, props.client))
      : ref({ name: "" });
    const site = ref({ name: "" });
    const custom_fields = ref({});
    const customFields = ref([]);
    const loading = ref(false);

    async function submit() {
      loading.value = true;
      const data = {
        client: state.value,
        site: site.value,
        custom_fields: formatCustomFields(
          customFields.value,
          custom_fields.value
        ),
      };
      try {
        const result = !!props.client
          ? await editClient(props.client.id, data)
          : await saveClient(data);
        notifySuccess(result);
        onDialogOK();
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    async function getClientCustomFieldValues() {
      loading.value = true;
      const data = await fetchClient(props.client.id);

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
      const fields = await fetchCustomFields({ model: "client" });
      customFields.value = fields.filter((field) => !field.hide_in_ui);
      if (props.client) getClientCustomFieldValues();
    });

    return {
      // reactive data
      state,
      site,
      customFields,
      custom_fields,
      loading,

      // methods
      submit,

      // dialog plugin
      onDialogHide,
    };
  },
};
</script>
