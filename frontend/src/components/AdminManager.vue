<template>
  <Card style="width: 65vw; max-width: 70vw; min-height: 50vh">
    <q-bar>
      <UiButton variant="ghost" size="icon" aria-label="refresh" ref="refresh" @click="getUsers" class="q-mr-sm"><RefreshCw class="h-4 w-4" /></UiButton>User Administration
      <q-space />
      <Tooltip :content="&quot;Close&quot;">
        <template #trigger>
        <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
        </template>
      </Tooltip>
    </q-bar>
    <div class="q-pa-md">
      <div class="q-gutter-sm">
        <UiButton variant="ghost" ref="new" @click="showAddUserModal"><Plus class="h-4 w-4" />New</UiButton>
      </div>
      <DataTable
        dense
        :rows="users"
        :columns="columns"
        row-key="id"
        hide-pagination
        sort-by="username"
        descending
        empty-message="No Users"
        @row-dblclick="showEditUserModal"
      >
        <template #header-is_active>
          <Tooltip :content="&quot;Enable User&quot;">
            <template #trigger>
            <Power class="h-[1.5em] w-[1.5em]" />
            </template>
          </Tooltip>
        </template>

        <template #row-menu="{ row }">
          <q-menu context-menu>
            <q-list dense style="min-width: 200px">
              <q-item
                clickable
                v-close-popup
                @click="showEditUserModal(row)"
              >
                <q-item-section side>
                  <Pencil />
                </q-item-section>
                <q-item-section>Edit</q-item-section>
              </q-item>
              <q-item
                clickable
                v-close-popup
                @click="deleteUser(row)"
                :disable="row.username === logged_in_user"
              >
                <q-item-section side>
                  <Trash2 />
                </q-item-section>
                <q-item-section>Delete</q-item-section>
              </q-item>

              <q-separator></q-separator>

              <q-item
                clickable
                v-close-popup
                @click="ResetPassword(row)"
                id="context-reset"
                :disable="row.social_accounts.length !== 0"
              >
                <q-item-section side>
                  <RotateCw />
                </q-item-section>
                <q-item-section>Reset Password</q-item-section>
              </q-item>

              <q-item
                clickable
                v-close-popup
                @click="reset2FA(row)"
                id="context-reset"
                :disable="row.social_accounts.length !== 0"
              >
                <q-item-section side>
                  <RotateCw />
                </q-item-section>
                <q-item-section>Reset Two-Factor Auth</q-item-section>
              </q-item>

              <q-separator></q-separator>

              <q-item
                clickable
                v-close-popup
                @click="showSSOAccounts(row)"
                id="context-reset"
                :disable="row.social_accounts.length === 0"
              >
                <q-item-section side>
                  <Users />
                </q-item-section>
                <q-item-section>Show Connected SSO Accounts</q-item-section>
              </q-item>

              <q-item
                clickable
                v-close-popup
                @click="showSessions(row)"
                id="context-reset"
              >
                <q-item-section side>
                  <Users />
                </q-item-section>
                <q-item-section>Show Active Sessions</q-item-section>
              </q-item>

              <q-separator></q-separator>

              <q-item clickable v-close-popup>
                <q-item-section>Close</q-item-section>
              </q-item>
            </q-list>
          </q-menu>
        </template>
        <template #cell-is_active="{ row }">
          <q-checkbox
            dense
            @update:model-value="toggleEnabled(row)"
            v-model="row.is_active"
            :disable="row.username === logged_in_user"
          />
        </template>
        <template #cell-sso="{ row }">
          <q-chip
            v-if="row.social_accounts.length > 0"
            color="primary"
            dense
            >SSO</q-chip
          >
        </template>
        <template #cell-name="{ row }">{{ row.first_name }} {{ row.last_name }}</template>
        <template #cell-last_login="{ row }">{{ row.last_login ? formatDate(row.last_login) : "Never" }}</template>
      </DataTable>
    </div>
  </Card>
</template>

<script>
import mixins from "@/mixins/mixins";
import Tooltip from "@/components/ui/Tooltip.vue";
import { computed } from "vue";
import { useQuasar } from "quasar";

import { mapState as piniaMapState } from "pinia";
import { useAuthStore } from "@/stores/auth";
import UserForm from "@/components/modals/admin/UserForm.vue";
import UserResetPasswordForm from "@/components/modals/admin/UserResetPasswordForm.vue";
import SSOAccountsTable from "@/ee/sso/components/SSOAccountsTable.vue";
import UserSessionsTable from "@/components/accounts/UserSessionsTable.vue";
import { useConfigStore } from "@/stores";
import Card from "@/components/ui/Card.vue";
import DataTable from "@/components/ui/DataTable.vue";
import { Power, Pencil, Trash2, RotateCw, Users } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

export default {
  components: {






 UiButton,





 Users,




 RotateCw,



 Trash2,


 Pencil,

 Power,
 Card, Tooltip, DataTable },
  name: "AdminManager",
  mixins: [mixins],
  setup() {
    // setup vuex
    const formatDate = computed(() => useConfigStore().formatDate);

    const $q = useQuasar();

    function showSSOAccounts(user) {
      $q.dialog({
        component: SSOAccountsTable,
        componentProps: {
          user,
        },
      });
    }

    async function showSessions(user) {
      $q.dialog({
        component: UserSessionsTable,
        componentProps: {
          user,
        },
      });
    }

    return {
      formatDate,
      showSSOAccounts,
      showSessions,
    };
  },
  data() {
    return {
      users: [],
      columns: [
        {
          name: "is_active",
          label: "Active",
          field: "is_active",
          align: "left",
          sortable: false,
        },
        {
          name: "sso",
          label: "",
          field: "sso",
          align: "left",
          sortable: true,
        },
        {
          name: "username",
          label: "Username",
          field: "username",
          align: "left",
          sortable: true,
        },
        {
          name: "name",
          label: "Name",
          field: "name",
          align: "left",
          sortable: true,
        },
        {
          name: "email",
          label: "Email",
          field: "email",
          align: "left",
          sortable: true,
        },
        {
          name: "last_login",
          label: "Last Login",
          field: "last_login",
          align: "left",
          sortable: true,
        },
        {
          name: "last_login_ip",
          label: "Last Logon From",
          field: "last_login_ip",
          align: "left",
          sortable: true,
        },
      ],
    };
  },
  methods: {
    getUsers() {
      this.$q.loading.show();
      this.$axios
        .get("/accounts/users/")
        .then((r) => {
          this.users = r.data;
          this.$q.loading.hide();
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    deleteUser(user) {
      this.$q
        .dialog({
          title: `Delete user ${user.username}?`,
          cancel: true,
          ok: { label: "Delete", color: "negative" },
        })
        .onOk(() => {
          this.$axios.delete(`/accounts/${user.id}/users/`).then(() => {
            this.getUsers();
            this.notifySuccess(`User ${user.username} was deleted!`);
          });
        });
    },
    showEditUserModal(user) {
      this.$q
        .dialog({
          component: UserForm,
          componentProps: {
            user: user,
          },
        })
        .onOk(() => {
          this.getUsers();
        });
    },
    showAddUserModal() {
      this.$q
        .dialog({
          component: UserForm,
        })
        .onOk(() => {
          this.getUsers();
        });
    },
    toggleEnabled(user) {
      if (user.username === this.logged_in_user) {
        return;
      }
      let text = !user.is_active
        ? "User enabled successfully"
        : "User disabled successfully";

      const data = {
        id: user.id,
        is_active: !user.is_active,
      };

      this.$axios.put(`/accounts/${data.id}/users/`, data).then(() => {
        this.notifySuccess(text);
      });
    },
    ResetPassword(user) {
      this.$q
        .dialog({
          component: UserResetPasswordForm,
          componentProps: {
            user: user,
          },
        })
        .onOk(() => {
          this.getUsers();
        });
    },
    reset2FA(user) {
      const data = {
        id: user.id,
      };

      this.$q
        .dialog({
          title: `Reset 2FA for ${user.username}?`,
          cancel: true,
          ok: { label: "Reset", color: "positive" },
        })
        .onOk(() => {
          this.$axios
            .put("/accounts/users/reset_totp/", data)
            .then((response) => {
              this.notifySuccess(response.data, 4000);
            });
        });
    },
  },
  computed: {
    ...piniaMapState(useAuthStore, {
      logged_in_user: (state) => state.username,
    }),
  },
  mounted() {
    this.getUsers();
  },
};
</script>
