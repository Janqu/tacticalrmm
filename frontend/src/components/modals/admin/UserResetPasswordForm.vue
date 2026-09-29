<template>
  <q-dialog ref="dialog" @hide="onHide">
    <Card style="width: 60vw">
      <q-form ref="form" @submit="onSubmit">
        <CardHeader class="row items-center">
          <div class="text-h6">{{ user.username }} Password Reset</div>
          <div class="flex-1 min-w-0" />
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
        </CardHeader>
        <CardContent class="row">
          <div class="col-2">New Password:</div>
          <div class="col-10">
            <q-input
              outlined
              dense
              v-model="password"
              :type="isPwd ? 'password' : 'text'"
              :rules="[(val) => !!val || '*Required']"
            >
              <template v-slot:append>
                <component :is="isPwd ? 'visibility_off' : 'visibility'" class="cursor-pointer" @click="isPwd = !isPwd" />
              </template>
            </q-input>
          </div>
        </CardContent>
        <CardFooter class="row items-center">
          <UiButton variant="default" type="submit">Reset</UiButton>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script>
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
  name: "UserResetPasswordForm",
  emits: ["cancel", "ok", "hide"],
  mixins: [mixins],
  props: { user: !Object },
  data() {
    return {
      password: "",
      isPwd: true,
    };
  },
  methods: {
    onSubmit() {
      this.$q.loading.show();
      let data = {
        id: this.user.id,
        password: this.password,
      };

      this.$axios
        .post("/accounts/users/reset/", data)
        .then(() => {
          this.onOk();
          this.$q.loading.hide();
          this.notifySuccess("User Password Reset!");
        })
        .catch(() => {
          this.$q.loading.hide();
        });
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
