<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="width: 60vw">
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm bg-transparent text-foreground">
        <Lock class="h-4 w-4" />
        <span class="text-base font-semibold tracking-tight">
          Reset Password
        </span>
        <div class="flex-1 min-w-0" />
        <UiButton variant="ghost" size="icon" aria-label="Close" v-close-popup>
          <X class="h-4 w-4" />
        </UiButton>
      </div>
      <Separator />
      <CardContent class="row gap-4 py-4">
        <div class="col-12">
          <UiLabel for="pass">New password:</UiLabel>
          <div class="relative">
            <UiInput
              id="pass"
              v-model="pass"
              :type="isPwd ? 'password' : 'text'"
              :rules="[(val) => !!val || '*Required']"
            />
            <UiButton
              variant="ghost"
              size="icon"
              class="absolute right-1 top-1/2 -translate-y-1/2 h-7 w-7"
              :aria-label="isPwd ? 'Show password' : 'Hide password'"
              @click="isPwd = !isPwd"
            >
              <component :is="isPwd ? Eye : EyeOff" class="h-4 w-4" />
            </UiButton>
          </div>
        </div>
        <div class="col-12">
          <UiLabel for="pass2">Confirm password:</UiLabel>
          <div class="relative">
            <UiInput
              id="pass2"
              v-model="pass2"
              :type="isPwd ? 'password' : 'text'"
              :rules="[(val) => val === pass || 'Passwords do not match']"
            />
            <UiButton
              variant="ghost"
              size="icon"
              class="absolute right-1 top-1/2 -translate-y-1/2 h-7 w-7"
              :aria-label="isPwd ? 'Show password' : 'Hide password'"
              @click="isPwd = !isPwd"
            >
              <component :is="isPwd ? Eye : EyeOff" class="h-4 w-4" />
            </UiButton>
          </div>
        </div>
      </CardContent>
      <Separator />
      <CardFooter class="px-4 py-4 justify-end">
        <UiButton variant="ghost" type="button" @click="onDialogCancel">
          Cancel
        </UiButton>
        <UiButton
          variant="brand"
          type="button"
          :disabled="!pass || pass !== pass2"
          @click="onOKClick"
        >
          <Loader2 v-if="loading" class="h-4 w-4 animate-spin" />
          <span>Reset</span>
        </UiButton>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script setup>
import { ref } from "vue";
import { useDialogPluginComponent } from "quasar";
import { X, Loader2, Eye, EyeOff, Lock } from "lucide-vue-next";
import { resetPass } from "@/api/accounts";
import { notifySuccess } from "@/utils/notify";

import UiButton from "@/components/ui/Button.vue";
import UiInput from "@/components/ui/Input.vue";
import UiLabel from "@/components/ui/Label.vue";
import Separator from "@/components/ui/Separator.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";

const pass = ref("");
const pass2 = ref("");
const isPwd = ref(true);
const loading = ref(false);

defineEmits([...useDialogPluginComponent.emits]);

const { dialogRef, onDialogHide, onDialogOK, onDialogCancel } =
  useDialogPluginComponent();

async function onOKClick() {
  loading.value = true;
  try {
    const ret = await resetPass(pass.value);
    notifySuccess(ret);
    onDialogOK();
  } finally {
    loading.value = false;
  }
}
</script>
