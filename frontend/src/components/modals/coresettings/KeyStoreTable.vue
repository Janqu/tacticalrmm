<template>
  <div>
    <div class="row">
      <div class="text-subtitle2">Global Key Store</div>
      <div class="flex-1 min-w-0" />
      <q-btn
        size="sm"
        color="grey-5"
        text-color="black"
        class="mr-2"
        :label="isPwd ? 'Show values' : 'Hide values'"
        :icon="isPwd ? 'visibility_off' : 'visibility'"
        @click="isPwd = !isPwd"
      />
      <UiButton variant="default" size="sm" text-color="black" @click="addKey"><Plus class="h-4 w-4" />Add key</UiButton>
    </div>
    <Separator />
    <DataTable
      dense
      row-key="id"
      :rows="keystore"
      :columns="columns"
      hide-pagination
      :page-size="0"
      :page-size-options="[0, 50, 100]"
      empty-message="No Keys added yet"
      @row-dblclick="editKey"
    >
      <template #cell-name="{ row }">{{ row.name }}</template>
      <template #cell-value="{ row }">{{ isPwd ? "****" : row.value }}</template>

      <template #row-menu="{ row }">
        <q-menu context-menu>
          <q-list dense style="min-width: 200px">
            <q-item clickable v-close-popup @click="editKey(row)">
              <q-item-section side>
                <Pencil />
              </q-item-section>
              <q-item-section>Edit</q-item-section>
            </q-item>
            <q-item clickable v-close-popup @click="deleteKey(row)">
              <q-item-section side>
                <Trash2 />
              </q-item-section>
              <q-item-section>Delete</q-item-section>
            </q-item>

            <Separator />

            <q-item clickable v-close-popup>
              <q-item-section>Close</q-item-section>
            </q-item>
          </q-list>
        </q-menu>
      </template>
    </DataTable>
  </div>
</template>

<script>
import KeyStoreForm from "@/components/modals/coresettings/KeyStoreForm.vue";
import mixins from "@/mixins/mixins";
import Separator from "@/components/ui/Separator.vue";
import DataTable from "@/components/ui/DataTable.vue";
import { Pencil, Trash2 } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

export default {
  components: {



    UiButton,

    DataTable,
    Trash2,

    Pencil,
    Separator,
  },
  name: "KeyStoreTable",
  mixins: [mixins],
  data() {
    return {
      keystore: [],
      isPwd: true,
      columns: [
        {
          name: "name",
          label: "Name",
          field: "name",
          align: "left",
          sortable: true,
        },
        {
          name: "value",
          label: "Value",
          field: "value",
          align: "left",
          sortable: true,
        },
      ],
    };
  },
  methods: {
    getKeyStore() {
      this.$q.loading.show();

      this.$axios
        .get("/core/keystore/")
        .then((r) => {
          this.$q.loading.hide();
          this.keystore = r.data;
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    addKey() {
      this.$q
        .dialog({
          component: KeyStoreForm,
        })
        .onOk(() => {
          this.getKeyStore();
        });
    },
    editKey(key) {
      this.$q
        .dialog({
          component: KeyStoreForm,
          componentProps: {
            globalKey: key,
          },
        })
        .onOk(() => {
          this.getKeyStore();
        });
    },
    deleteKey(key) {
      this.$q
        .dialog({
          title: `Delete key: ${key.name}?`,
          cancel: true,
          ok: { label: "Delete", color: "negative" },
        })
        .onOk(() => {
          this.$q.loading.show();
          this.$axios
            .delete(`/core/keystore/${key.id}/`)
            .then(() => {
              this.getKeyStore();
              this.$q.loading.hide();
              this.notifySuccess(`key: ${key.name} was deleted!`);
            })
            .catch(() => {
              this.$q.loading.hide();
            });
        });
    },
  },
  mounted() {
    this.getKeyStore();
  },
};
</script>
