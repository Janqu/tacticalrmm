<template>
  <q-dialog ref="dialog" @hide="onHide">
    <Card class="q-dialog-plugin" style="width: 60vw">
      <q-bar>
        {{ title }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <q-form @submit="submit">
        <CardHeader v-if="copyPolicy">
          <div class="text-subtitle1">
            You are copying checks and tasks from Policy:
            <b>{{ copyPolicy.name }}</b> into a new policy.
          </div>
        </CardHeader>
        <CardContent class="row">
          <div class="col-2">Name:</div>
          <div class="col-10">
            <q-input
              outlined
              dense
              v-model="localPolicy.name"
              :rules="[(val) => !!val || '*Required']"
            />
          </div>
        </CardContent>
        <CardContent class="row">
          <div class="col-2">Description:</div>
          <div class="col-10">
            <q-input outlined dense v-model="localPolicy.desc" />
          </div>
        </CardContent>
        <CardContent class="row">
          <div class="col-2">Active:</div>
          <div class="col-10">
            <q-toggle v-model="localPolicy.active" color="green" />
          </div>
        </CardContent>
        <CardFooter class="row">
          <div class="col-2">Enforced:</div>
          <div class="col-10">
            <q-toggle v-model="localPolicy.enforced" color="green" />
          </div>
        </CardFooter>
        <CardFooter class="justify-end">
          <UiButton variant="ghost" v-close-popup>Cancel</UiButton>
          <UiButton variant="ghost" type="submit">Submit</UiButton>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script>
import mixins from "@/mixins/mixins";

import Tooltip from "@/components/ui/Tooltip.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";
export default {
  components: {


 UiButton,

 CardHeader, CardContent, CardFooter,
 Card, Tooltip },
  name: "PolicyForm",
  emits: ["hide", "ok", "cancel"],
  mixins: [mixins],
  props: { policy: Object, copyPolicy: Object },
  data() {
    return {
      localPolicy: {
        name: "",
        desc: "",
        enforced: false,
        active: false,
      },
    };
  },
  computed: {
    title() {
      return this.editing ? "Edit Policy" : "Add Policy";
    },
    editing() {
      return !!this.policy;
    },
  },
  methods: {
    submit() {
      this.$q.loading.show();

      let data = {
        ...this.localPolicy,
      };

      if (this.editing) {
        this.$axios
          .put(`/automation/policies/${data.id}/`, data)
          .then(() => {
            this.$q.loading.hide();
            this.onOk();
            this.notifySuccess("Policy edited!");
          })
          .catch(() => {
            this.$q.loading.hide();
          });
      } else {
        if (this.copyPolicy) {
          data.copyId = this.copyPolicy.id;
        }

        this.$axios
          .post("/automation/policies/", data)
          .then(() => {
            this.$q.loading.hide();
            this.onOk();
            this.notifySuccess(
              "Policy added. Now you can add Tasks and Checks!"
            );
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
    // If pk prop is set that means we are editting
    if (this.policy) {
      this.localPolicy.id = this.policy.id;
      this.localPolicy.name = this.policy.name;
      this.localPolicy.desc = this.policy.desc;
      this.localPolicy.enforced = this.policy.enforced;
      this.localPolicy.active = this.policy.active;
    }
  },
};
</script>
