<template>
  <Card class="q-dialog-plugin" style="width: 60vw">
    <q-bar>
      {{ title }}
      <q-space />
      <Tooltip :content="&quot;Close&quot;">
        <template #trigger>
        <UiButton variant="ghost" size="icon" aria-label="close" @click="onDialogHide"><X class="h-4 w-4" /></UiButton>
        </template>
      </Tooltip>
    </q-bar>
    <q-form @submit="submit">
        <!-- name -->       <CardHeader>
        <q-input
          label="Name"
          outlined
          dense
          v-model="localKey.name"
          :rules="[(val) => !!val || '*Required']"
        />
      </CardHeader>

        <!-- value -->       <CardFooter>
        <q-input
          label="Value"
          outlined
          dense
          v-model="localKey.value"
          :type="isPwd ? 'password' : 'text'"
          :rules="[(val) => !!val || '*Required']"
          ><template v-slot:append>
            <component :is="isPwd ? 'visibility_off' : 'visibility'" class="cursor-pointer" @click="isPwd = !isPwd" />
          </template>
        </q-input>
      </CardFooter>

      <CardFooter class="justify-end">
        <UiButton variant="ghost" @click="onDialogHide">Cancel</UiButton>
        <UiButton variant="ghost" type="submit">Submit</UiButton>
      </CardFooter>
    </q-form>
  </Card>
</template>

<script>
import { useDialogComponent } from "@/composables/dialog";
import mixins from "@/mixins/mixins";

import Tooltip from "@/components/ui/Tooltip.vue";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";
export default {
  components: {


 UiButton,

 CardHeader, CardFooter,
 Card, Tooltip },
  name: "KeyStoreForm",
  emits: ["ok", "hide"],
  mixins: [mixins],
  props: { globalKey: Object },
  setup() {
    const { onDialogOK, onDialogHide } = useDialogComponent();
    return { onDialogOK, onDialogHide };
  },
  data() {
    return {
      isPwd: true,
      localKey: {
        name: "",
        value: "",
      },
    };
  },
  computed: {
    title() {
      return this.editing ? "Edit Global Key" : "Add Global Key";
    },
    editing() {
      return !!this.globalKey;
    },
  },
  methods: {
    submit() {
      this.$q.loading.show();

      let data = {
        ...this.localKey,
      };

      if (this.editing) {
        this.$axios
          .put(`/core/keystore/${data.id}/`, data)
          .then(() => {
            this.$q.loading.hide();
            this.onDialogOK();
            this.notifySuccess("Key was edited!");
          })
          .catch(() => {
            this.$q.loading.hide();
          });
      } else {
        this.$axios
          .post("/core/keystore/", data)
          .then(() => {
            this.$q.loading.hide();
            this.onDialogOK();
            this.notifySuccess("Key was added!");
          })
          .catch(() => {
            this.$q.loading.hide();
          });
      }
    },
  },
  mounted() {
    // If pk prop is set that means we are editing
    if (this.globalKey) Object.assign(this.localKey, this.globalKey);
  },
};
</script>
