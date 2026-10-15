<template>
  <Card class="q-dialog-plugin" style="width: 60vw">
    <q-bar>
      Edit Alert Template assigned to {{ type }}
      <q-space />
      <Tooltip :content="&quot;Close&quot;">
        <template #trigger>
        <UiButton variant="ghost" size="icon" aria-label="close" @click="onDialogHide"><X class="h-4 w-4" /></UiButton>
        </template>
      </Tooltip>
    </q-bar>
    <q-form @submit.prevent="submit" ref="form">
      <CardHeader v-if="options.length > 0">
        <q-select
          v-model="selectedTemplate"
          :options="options"
          outlined
          dense
          clearable
          emit-value
          map-options
          :label="capitalize(type) + ' Alert Template'"
        >
        </q-select>
      </CardHeader>
      <CardFooter v-else>
        No Alert Templates have been setup. Go to Settings > Alerts Manager
      </CardFooter>
      <CardFooter class="justify-end">
        <UiButton variant="ghost" @click="onDialogHide">Cancel</UiButton>
        <UiButton variant="ghost" v-if="options.length > 0" type="submit">Submit</UiButton>
      </CardFooter>
    </q-form>
  </Card>
</template>

<script>
import { useDialogComponent } from "@/composables/dialog";
import mixins from "@/mixins/mixins";

import Tooltip from "@/components/ui/Tooltip.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import Card from "@/components/ui/Card.vue";
import UiButton from "@/components/ui/Button.vue";
export default {
  components: {


 UiButton,

 Card,
 CardHeader, CardFooter, Tooltip },
  name: "AlertTemplateAdd",
  emits: ["ok", "hide"],
  props: {
    object: !Object,
    type: {
      required: true,
      type: String,
      validator: function (value) {
        // The value must match one of these strings
        return ["site", "client", "policy"].includes(value);
      },
    },
  },
  mixins: [mixins],
  setup() {
    const { onDialogOK, onDialogHide } = useDialogComponent();
    return { onDialogOK, onDialogHide };
  },
  data() {
    return {
      selectedTemplate: null,
      options: [],
    };
  },
  methods: {
    submit() {
      // close because nothing was edited
      if (this.object.alert_template === this.selectedTemplate) {
        this.onDialogHide();
        return;
      }

      this.$q.loading.show();

      let url = "";
      let data = {};
      if (this.type === "client") {
        url = `/clients/${this.object.id}/`;
        data = {
          client: { id: this.object.id, alert_template: this.selectedTemplate },
        };
      } else if (this.type === "site") {
        url = `/clients/sites/${this.object.id}/`;
        data = {
          site: { id: this.object.id, alert_template: this.selectedTemplate },
        };
      } else if (this.type === "policy") {
        url = `/automation/policies/${this.object.id}/`;
        data = { id: this.object.id, alert_template: this.selectedTemplate };
      }

      const text = this.selectedTemplate ? "assigned" : "removed";
      this.$axios
        .put(url, data)
        .then(() => {
          this.$q.loading.hide();
          this.onDialogOK();
          this.notifySuccess(`Alert Template ${text} successfully!`);
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    getAlertTemplates() {
      this.$q.loading.show();
      this.$axios
        .get("/alerts/templates/")
        .then((r) => {
          this.options = r.data.map((template) => ({
            label: template.name,
            value: template.id,
          }));
          this.$q.loading.hide();
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
  },
  mounted() {
    this.getAlertTemplates();
    this.selectedTemplate = this.object.alert_template;
  },
};
</script>
