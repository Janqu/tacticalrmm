<template>
  <q-dialog ref="dialog" @hide="onHide">
    <Card class="q-dialog-plugin" style="width: 60vw">
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm bg-transparent text-foreground">
        <Settings2 class="h-4 w-4" />
        <span class="text-base font-semibold tracking-tight">{{ title }}</span>
        <div class="flex-1 min-w-0" />
        <UiButton v-close-popup variant="ghost" size="icon" aria-label="Close">
          <X class="h-4 w-4" />
        </UiButton>
      </div>
      <Separator />
      <q-form @submit="submit">
                             
        <CardHeader>
          <q-select
            v-model="localField.model"
            label="Target"
            :options="modelOptions"
            map-options
            emit-value
            outlined
            dense
            :disable="editing"
            :rules="[(val) => !!val || '*Required']"
          />
        </CardHeader>
                     
        <CardContent>
          <q-input
            v-model="localField.name"
            label="Name"
            outlined
            dense
            :rules="[(val) => !!val || '*Required']"
          />
        </CardContent>
                            
        <CardContent>
          <q-select
            label="Field Type"
            :options="typeOptions"
            map-options
            v-model="localField.type"
            emit-value
            outlined
            dense
            :disable="editing"
            :rules="[(val) => !!val || '*Required']"
            @update:model-value="clear"
          />
        </CardContent>
                                                                        
        <CardContent v-if="localField.type === 'single' || localField.type == 'multiple'">
          <q-select
            v-model="localField.options"
            dense
            label="Input Options (press Enter after typing each option)"
            filled
            use-input
            use-chips
            multiple
            hide-dropdown-icon
            input-debounce="0"
            new-value-mode="add-unique"
            @update:model-value="
              localField.default_value_string = '';
              localField.default_values_multiple = [];
            "
          />
        </CardContent>
                              
        <CardContent v-if="!!localField.type">
                                     
          <q-input
            v-if="localField.type === 'datetime'"
            v-model="localField.default_value_string"
            type="datetime-local"
            dense
            label="Default Value"
            stack-label
            outlined
            :rules="defaultValueRules"
            reactive-rules
          />

                               
          <q-toggle
            v-else-if="localField.type == 'checkbox'"
            v-model="localField.default_value_bool"
            label="Default Value"
            color="green"
          />

                                  
          <q-select
            v-else-if="localField.type === 'single'"
            v-model="localField.default_value_string"
            label="Default Value"
            :options="localField.options"
            outlined
            dense
            :rules="defaultValueRules"
            reactive-rules
          />

                                    
          <q-select
            v-else-if="localField.type === 'multiple'"
            v-model="localField.default_values_multiple"
            label="Default Value(s)"
            :options="localField.options"
            outlined
            dense
            multiple
            :rules="defaultValueRules"
            reactive-rules
          />

                                      
          <q-input
            v-else
            v-model="localField.default_value_string"
            label="Default Value"
            :type="localField.type === 'text' ? 'text' : 'number'"
            outlined
            dense
            :rules="defaultValueRules"
            reactive-rules
            autogrow
          />
        </CardContent>
        <CardFooter>
          <q-toggle
            v-if="localField.type !== 'checkbox'"
            v-model="localField.required"
            label="Required"
            color="green"
          />
          <q-toggle
            v-model="localField.hide_in_ui"
            label="Hide in Dashboard"
            color="green"
          />
          <q-toggle
            v-model="localField.hide_in_summary"
            label="Hide in Summary Tab"
            color="green"
          />
        </CardFooter>
<CardFooter class="px-4 py-4 justify-end">
          <UiButton v-close-popup variant="ghost" type="button">
            Cancel
          </UiButton>
          <UiButton variant="brand" type="submit">
            <Loader2 v-if="loading" class="h-4 w-4 animate-spin" />
            <span>Submit</span>
          </UiButton>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script>
import { Settings2, X, Loader2 } from "lucide-vue-next";
import mixins from "@/mixins/mixins";

import UiButton from "@/components/ui/Button.vue";
import Separator from "@/components/ui/Separator.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";

export default {
  name: "CustomFieldsForm",
  components: {


CardHeader, CardContent, CardFooter,

Card,
Separator,UiButton, Settings2, X, Loader2 },
  mixins: [mixins],
  props: { field: Object, model: String },
  emits: ["hide", "ok", "cancel"],
  data() {
    return {
      loading: false,
      localField: {
        name: "",
        model: "",
        type: "",
        options: [],
        required: false,
        default_value_string: "",
        default_value_bool: false,
        default_values_multiple: [],
        hide_in_ui: false,
        hide_in_summary: false,
      },
      modelOptions: [
        { label: "Client", value: "client" },
        { label: "Site", value: "site" },
        { label: "Agent", value: "agent" },
      ],
      typeOptions: [
        { label: "Text", value: "text" },
        { label: "Number", value: "number" },
        { label: "Dropdown Single", value: "single" },
        { label: "Dropdown Multiple", value: "multiple" },
        { label: "DateTime", value: "datetime" },
        { label: "Checkbox", value: "checkbox" },
      ],
    };
  },
  computed: {
    title() {
      return this.editing ? "Edit Custom Field" : "Add Custom Field";
    },
    editing() {
      return !!this.field;
    },
    defaultValueRules() {
      if (this.localField.required) {
        return [
          (val) => !!val || "Default Value needs to be set for required fields",
        ];
      } else {
        return [];
      }
    },
  },
  mounted() {
    // If pk prop is set that means we are editing
    if (this.field) Object.assign(this.localField, this.field);

    // Set model to current tab
    if (this.model) this.localField.model = this.model;
  },
  methods: {
    submit() {
      this.loading = true;
      this.$q.loading.show();

      let data = {
        ...this.localField,
      };

      if (this.editing) {
        this.$axios
          .put(`/core/customfields/${data.id}/`, data)
          .then(() => {
            this.$q.loading.hide();
            this.onOk();
            this.notifySuccess("Custom field edited!");
          })
          .catch(() => {
            this.$q.loading.hide();
          })
          .finally(() => {
            this.loading = false;
          });
      } else {
        this.$axios
          .post("/core/customfields/", data)
          .then(() => {
            this.$q.loading.hide();
            this.onOk();
            this.notifySuccess("Custom field added!");
          })
          .catch(() => {
            this.$q.loading.hide();
          })
          .finally(() => {
            this.loading = false;
          });
      }
    },
    clear() {
      this.localField.options = [];
      this.localField.required = false;
      this.localField.default_value_string = "";
      this.localField.default_values_multiple = [];
      this.localField.default_value_bool = false;
    },
    show() {
      this.$refs.dialog.show();
    },
    hide() {
      this.$refs.dialog.hide();
    },
    onHide() {
      this.$emit("hide");
    },
    onOk() {
      this.$emit("ok");
      this.hide();
    },
  },
};
</script>
