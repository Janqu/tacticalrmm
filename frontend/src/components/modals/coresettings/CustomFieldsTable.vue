<template>
  <q-table
    dense
    :rows="data"
    :columns="columns"
    v-model:pagination="pagination"
    row-key="id"
    binary-state-sort
    hide-pagination
    virtual-scroll
    :rows-per-page-options="[0]"
    no-data-label="No Custom Fields"
  >
    <!-- body slots -->
    <template v-slot:body="props">
      <q-tr
        :props="props"
        class="cursor-pointer"
        @dblclick="editCustomField(props.row)"
      >
        <!-- context menu -->
        <q-menu context-menu>
          <q-list dense style="min-width: 200px">
            <q-item clickable v-close-popup @click="editCustomField(props.row)">
              <q-item-section side>
                <Pencil />
              </q-item-section>
              <q-item-section>Edit</q-item-section>
            </q-item>
            <q-item
              clickable
              v-close-popup
              @click="deleteCustomField(props.row)"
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
        <!-- name -->
        <Tooltip :content="&quot;ID: {{ props.row.id }}&quot;">
          <template #trigger>
          <q-td>
            {{ props.row.name }}
          </q-td>
          </template>
        </Tooltip>
        <!-- type -->
        <q-td>
          {{ capitalize(props.row.type) }}
        </q-td>
        <!-- hide in ui -->
        <q-td>
          <Check v-if="props.row.hide_in_ui" />
        </q-td>
        <!-- hide in summary tab -->
        <q-td>
          <Check v-if="props.row.hide_in_summary" />
        </q-td>
        <!-- default value -->
        <q-td v-if="props.row.type === 'checkbox'">
          {{ props.row.default_value_bool }}
        </q-td>
        <q-td v-else-if="props.row.type === 'multiple'">
          <span v-if="props.row.default_values_multiple.length > 0">{{
            props.row.default_values_multiple
          }}</span>
        </q-td>
        <q-td v-else>
          {{ truncateText(props.row.default_value_string) }}
          <q-tooltip
            v-if="props.row.default_value_string.length >= 60"
            style="font-size: 12px"
            >{{ props.row.default_value_string }}</q-tooltip
          >
        </q-td>
        <!-- required -->
        <q-td>
          <Check v-if="props.row.required" />
        </q-td>
      </q-tr>
    </template>
  </q-table>
</template>

<script>
import CustomFieldsForm from "@/components/modals/coresettings/CustomFieldsForm.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import mixins from "@/mixins/mixins";
import { Pencil, Trash2, Check } from "lucide-vue-next";

export default {
  components: {


 Check,

 Trash2,
 Pencil, Tooltip },
  name: "CustomFieldsTable",
  emits: ["refresh"],
  mixins: [mixins],
  props: {
    data: !Array,
  },
  data() {
    return {
      pagination: {
        rowsPerPage: 0,
        sortBy: "name",
        descending: true,
      },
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
