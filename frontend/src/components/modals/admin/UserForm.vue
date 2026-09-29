<template>
  <q-dialog ref="dialog" @hide="onHide">
    <Card style="min-width: 85vh">
      <q-form ref="form" @submit="onSubmit">
        <CardHeader class="row items-center">
          <div class="text-h6">{{ title }}</div>
          <div class="flex-1 min-w-0" />
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
        </CardHeader>

        <CardContent class="row">
          <div class="col-2">Username:</div>
          <div class="col-10">
            <q-input
              outlined
              dense
              v-model="localUser.username"
              :rules="[(val) => !!val || '*Required']"
              class="p-0"
            />
          </div>
        </CardContent>
        <CardContent class="row" v-if="!user">
          <div class="col-2">Password:</div>
          <div class="col-10">
            <q-input
              outlined
              dense
              v-model="localUser.password"
              :type="isPwd ? 'password' : 'text'"
              :rules="[(val) => !!val || '*Required']"
              class="p-0"
            >
              <template v-slot:append>
                <component :is="isPwd ? 'visibility_off' : 'visibility'" class="cursor-pointer" @click="isPwd = !isPwd" />
              </template>
            </q-input>
          </div>
        </CardContent>
        <CardContent class="row">
          <div class="col-2">Email:</div>
          <div class="col-10">
            <q-input
              outlined
              dense
              v-model="localUser.email"
              :rules="[(val) => isValidEmail(val) || 'Invalid email']"
              class="p-0"
            />
          </div>
        </CardContent>
        <CardContent class="row">
          <div class="col-2">First Name:</div>
          <div class="col-10">
            <q-input outlined dense v-model="localUser.first_name" />
          </div>
        </CardContent>
        <CardContent class="row">
          <div class="col-2">Last Name:</div>
          <div class="col-10">
            <q-input outlined dense v-model="localUser.last_name" />
          </div>
        </CardContent>
        <CardContent class="row">
          <div class="col-2">Active:</div>
          <div class="col-10">
            <q-checkbox
              v-model="localUser.is_active"
              :disable="localUser.username === logged_in_user"
            />
          </div>
        </CardContent>
        <CardContent class="row">
          <div class="col-2">Role:</div>
          <template v-if="roles.length === 0"
            ><span
              >No roles have been created. Create some from Settings >
              Permissions Manager</span
            ></template
          >
          <template v-else
            ><q-select
              map-options
              emit-value
              outlined
              dense
              options-dense
              v-model="localUser.role"
              :options="roles"
              class="col-10"
          /></template>
        </CardContent>
        <CardContent>
          <q-checkbox
            label="Deny Dashboard Logins"
            left-label
            v-model="localUser.block_dashboard_login"
            :disable="localUser.username === logged_in_user"
          />
        </CardContent>
        <CardFooter class="row items-center">
          <UiButton variant="default" :disable="!disableSave" type="submit">Save</UiButton>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script>
import { mapState as piniaMapState } from "pinia";
import { useAuthStore } from "@/stores/auth";
import mixins from "@/mixins/mixins";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

export default {
  components: {


    UiButton,

    CardHeader, CardContent, CardFooter,
    Card,
  },
  name: "UserForm",
  emits: ["cancel", "ok", "hide"],
  mixins: [mixins],
  props: { user: !Object },
  data() {
    return {
      localUser: {
        is_active: true,
        block_dashboard_login: false,
      },
      roles: [],
      isPwd: true,
    };
  },
  computed: {
    disableSave() {
      if (this.user) {
        return !!this.localUser.username;
      } else {
        return !!this.localUser.username && !!this.localUser.password;
      }
    },
    title() {
      return this.user ? "Edit User" : "Add User";
    },
    ...piniaMapState(useAuthStore, {
      logged_in_user: (state) => state.username,
    }),
  },
  methods: {
    getRoles() {
      this.$axios.get("/accounts/roles/").then((r) => {
        this.roles = r.data.map((role) => ({
          label: role.name,
          value: role.id,
        }));
      });
    },
    onSubmit() {
      this.$q.loading.show();
      delete this.localUser.last_login;

      if (this.user) {
        // dont allow updating is_active if username is same as logged in user
        if (this.localUser.username === this.logged_in_user) {
          delete this.localUser.is_active;
          delete this.localUser.deny_dashboard_login;
        }

        this.$axios
          .put(`/accounts/${this.localUser.id}/users/`, this.localUser)
          .then(() => {
            this.$q.loading.hide();
            this.onOk();
            this.notifySuccess("User edited!");
          })
          .catch(() => {
            this.$q.loading.hide();
          });
      } else {
        this.$axios
          .post("/accounts/users/", this.localUser)
          .then((r) => {
            this.$q.loading.hide();
            this.onOk();
            this.notifySuccess(`User ${r.data} was added!`);
          })
          .catch(() => {
            this.$q.loading.hide();
          });
      }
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
  mounted() {
    this.getRoles();

    if (this.user) Object.assign(this.localUser, this.user);
  },
};
</script>
