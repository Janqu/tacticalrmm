<template>
  <DataTable
    dense
    :rows="data"
    :columns="columns"
    row-key="id"
    :page-size="0"
    hide-pagination
    empty-message="No Custom Fields"
    sort-by="name"
    descending
    @row-dblclick="editCustomField"
  >
    <!-- context menu -->
    <template #row-menu="{ row }">
      <q-menu context-menu>
        <q-list dense style="min-width: 200px">
          <q-item clickable v-close-popup @click="editCustomField(row)">
            <q-item-section side>
              <Pencil />
            </q-item-section>
            <q-item-section>Edit</q-item-section>
          </q-item>
          <q-item
            clickable
            v-close-popup
            @click="deleteCustomField(row)"
          >
            <q-item-section side>
              <Trash2 />
            </q-item-section>
            <q-item-section>Delete</q-item-section>
          </q-item>

          <q-separator></q-separator>

          <q-item clickable v-close-popup>
            <q-item-section>Close</q-item-section>
          </q-item>
        </q-list>
      </q-menu>
    </template>
    <!-- name -->
    <template #cell-name="{ row }">
      <Tooltip :content="&quot;ID: {{ row.id }}&quot;">
        <template #trigger>
          <span>{{ row.name }}</span>
        </template>
      </Tooltip>
    </template>
    <!-- type -->
    <template #cell-type="{ row }">
      {{ capitalize(row.type) }}
    </template>
    <!-- hide in ui -->
    <template #cell-hide_in_ui="{ row }">
      <Check v-if="row.hide_in_ui" />
    </template>
    <!-- hide in summary tab -->
    <template #cell-hide_in_summary="{ row }">
      <Check v-if="row.hide_in_summary" />
    </template>
    <!-- default value -->
    <template #cell-default_value="{ row }">
      <template v-if="row.type === 'checkbox'">{{ row.default_value_bool }}</template>
      <template v-else-if="row.type === 'multiple'">
        <span v-if="row.default_values_multiple.length > 0">{{
          row.default_values_multiple
        }}</span>
      </template>
      <template v-else>
        {{ truncateText(row.default_value_string) }}
        <q-tooltip
          v-if="row.default_value_string.length >= 60"
          style="font-size: 12px"
          >{{ row.default_value_string }}</q-tooltip
        >
      </template>
    </template>
    <!-- required -->
    <template #cell-required="{ row }">
      <Check v-if="row.required" />
    </template>
  </DataTable>
</template>

<script>
import CustomFieldsForm from "@/components/modals/coresettings/CustomFieldsForm.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import DataTable from "@/components/ui/DataTable.vue";
import mixins from "@/mixins/mixins";
import { Pencil, Trash2, Check } from "lucide-vue-next";

export default {
  components: {
    DataTable,
    Check,
    Trash2,
    Pencil,
    Tooltip,
  },
  name: "CustomFieldsTable",
  emits: ["refresh"],
  mixins: [mixins],
  props: {
    data: !Array,
  },
  data() {
    return {
      columns: [
        {
          name: "name",
          label: "Name",
          field: "name",
          align: "left",
          sortable: true,
        },
        {
          name: "type",
          label: "Field Type",
          field: "type",
          align: "left",
          sortable: true,
        },
        {
          name: "hide_in_ui",
          label: "Hide in UI",
          field: "hide_in_ui",
          align: "left",
          sortable: true,
        },
        {
          name: "hide_in_summary",
          label: "Hide in Summary Tab",
          field: "hide_in_summary",
          align: "left",
          sortable: true,
        },
        {
          name: "default_value",
          label: "Default Value",
          field: "default_value",
          align: "left",
          sortable: true,
        },
        {
          name: "required",
          label: "Required",
          field: "required",
          align: "left",
          sortable: true,
        },
      ],
    };
  },
  methods: {
    editCustomField(field) {
      this.$q
        .dialog({
          component: CustomFieldsForm,
          componentProps: {
            field: field,
          },
        })
        .onOk(() => {
          this.refresh();
        });
    },
    deleteCustomField(field) {
      this.$q
        .dialog({
          title: `Delete custom field ${field.name}?`,
          cancel: true,
          ok: { label: "Delete", color: "negative" },
        })
        .onOk(() => {
          this.$q.loading.show();
          this.$axios
            .delete(`/core/customfields/${field.id}/`)
            .then(() => {
              this.refresh();
              this.$q.loading.hide();
              this.notifySuccess(`Custom Field ${field.name} was deleted!`);
            })
            .catch(() => {
              this.$q.loading.hide();
            });
        });
    },
    refresh() {
      this.$emit("refresh");
    },
  },
};
</script>
