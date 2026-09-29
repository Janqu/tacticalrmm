<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card style="min-width: 60vw; height: 75vh">
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm">
        <UiButton variant="ghost" size="icon" aria-label="refresh" @click="getRoles" class="mr-2"><RefreshCw class="h-4 w-4" /></UiButton>
        <div class="flex-1 min-w-0" />Manage Roles
        <div class="flex-1 min-w-0" />
        <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
      </div>
      <q-table
        dense
        :table-class="{
          'table-bgcolor': !$q.dark.isActive,
          'table-bgcolor-dark': $q.dark.isActive,
        }"
        class="tabs-tbl-sticky"
        style="max-height: 70vh"
        binary-state-sort
        virtual-scroll
        :rows="roles"
        :columns="columns"
        row-key="id"
        :pagination="{ rowsPerPage: 0, sortBy: 'name', descending: false }"
        no-data-label="No Roles"
        :rows-per-page-options="[0]"
      >
        <template v-slot:top>
          <UiButton variant="ghost" @click="showAddRoleModal"><Plus class="h-4 w-4" />New Role</UiButton>
        </template>
        <template v-slot:body="props">
          <q-tr
            :props="props"
            @dblclick="showEditRoleModal(props.row)"
            class="cursor-pointer"
          >
            <q-menu context-menu auto-close>
              <q-list dense style="min-width: 200px">
                <q-item clickable @click="showEditRoleModal(props.row)">
                  <q-item-section side>
                    <Pencil />
                  </q-item-section>
                  <q-item-section>Edit</q-item-section>
                </q-item>
                <q-item
                  clickable
                  @click="deleteRole(props.row)"
                  :disable="props.row.user_count > 0"
                >
                  <q-item-section side>
                    <Trash2 />
                  </q-item-section>
                  <q-item-section>Delete</q-item-section>
                </q-item>

                <Separator />

                <q-item clickable>
                  <q-item-section>Close</q-item-section>
                </q-item>
              </q-list>
            </q-menu>
            <q-td key="name" :props="props">{{ props.row.name }}</q-td>
            <q-td key="is_superuser" :props="props">
              <Check class="h-4 w-4 text-primary" v-if="props.row.is_superuser" />
            </q-td>
            <q-td key="user_count" :props="props">
              {{ props.row.user_count }}
            </q-td>
          </q-tr>
        </template>
      </q-table>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { ref, onMounted } from "vue";
import { useQuasar, useDialogPluginComponent } from "quasar";
import { fetchRoles, removeRole } from "@/api/accounts";
import { notifySuccess } from "@/utils/notify";

// ui imports
import RolesForm from "@/components/accounts/RolesForm.vue";
import Separator from "@/components/ui/Separator.vue";
import Card from "@/components/ui/Card.vue";
import { Pencil, Trash2, Check } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

// static data
const columns = [
  { name: "name", label: "Name", field: "name", align: "left", sortable: true },
  {
    name: "is_superuser",
    label: "Superuser",
    field: "is_superuser",
    align: "left",
    sortable: true,
  },
  {
    name: "user_count",
    label: "Assigned Users",
    field: "user_count",
    align: "left",
    sortable: true,
  },
];

export default {
  components: {





    UiButton,




    Check,



    Trash2,


    Pencil,

    Card,
    Separator,
  },
  name: "PermissionsManager",
  emits: [...useDialogPluginComponent.emits],
  setup() {
    // setup quasar
    const $q = useQuasar();
    const { dialogRef, onDialogHide } = useDialogPluginComponent();

    // permission manager logic
    const roles = ref([]);
    const loading = ref(false);

    function showEditRoleModal(role) {
      $q.dialog({
        component: RolesForm,
        componentProps: {
          role: role,
        },
      }).onOk(getRoles);
    }

    function showAddRoleModal() {
      $q.dialog({
        component: RolesForm,
      }).onOk(getRoles);
    }

    async function getRoles() {
      loading.value = true;
      roles.value = await fetchRoles();
      loading.value = false;
    }

    async function deleteRole(role) {
      $q.dialog({
        title: `Delete role ${role.name}?`,
        cancel: true,
        ok: { label: "Delete", color: "negative" },
      }).onOk(async () => {
        try {
          $q.loading.show();
          const result = await removeRole(role.id);
          notifySuccess(result);
          await getRoles();
        } catch (e) {
          console.error(e);
        }
        $q.loading.hide();
      });
    }

    // vue lifecycle hooks
    onMounted(getRoles);

    return {
      // reactive data
      roles,
      loading,

      // non-reactive data
      columns,

      // methods
      getRoles,
      deleteRole,
      showAddRoleModal,
      showEditRoleModal,

      // quasar dialog
      dialogRef,
      onDialogHide,
    };
  },
};
</script>
