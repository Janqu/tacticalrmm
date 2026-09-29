<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <q-dialog persistent ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="width: 35vw; max-width: 35vw">
      <q-bar>
        {{ props.provider ? "Edit OIDC Provider" : "Add OIDC Provider" }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>

        <!-- name -->     <CardHeader>
        <q-input
          :readonly="!!props.provider"
          :disable="!!props.provider"
          label="Provider Name"
          outlined
          dense
          v-model="localProvider.name"
          :rules="[
            (val) => !!val || '*Required',
            (val) =>
              /^[a-zA-Z0-9_-]+$/.test(val) ||
              'Only letters, numbers, hyphens, and underscores are allowed',
          ]"
          hint="A unique identifier for the SSO provider. Avoid spaces and special characters, as this will be part of the callback URL."
        />
      </CardHeader>

        <!-- url -->     <CardContent>
        <q-input
          label="Issuer URL"
          outlined
          dense
          v-model="localProvider.server_url"
          :rules="[(val) => !!val || '*Required']"
          hint="The OpenID Connect Issuer URL provided by the SSO provider. This is typically the base URL where the provider hosts their OIDC configuration."
        />
      </CardContent>

        <!-- client id -->     <CardContent>
        <q-input
          label="Client ID"
          outlined
          dense
          v-model="localProvider.client_id"
          :rules="[(val) => !!val || '*Required']"
        />
      </CardContent>

        <!-- secret -->     <CardContent>
        <q-input
          v-model="localProvider.secret"
          filled
          :type="hideSecret ? 'password' : 'text'"
          label="Secret"
          outlined
          dense
          :rules="[(val) => !!val || '*Required']"
        >
          <template v-slot:append>
            <component :is="hideSecret ? 'visibility_off' : 'visibility'" class="cursor-pointer" @click="hideSecret = !hideSecret" />
          </template>
        </q-input>
      </CardContent>

      <CardFooter>
        <tactical-dropdown
          label="Default User Role"
          :options="roleOptions"
          outlined
          dense
          clearable
          mapOptions
          filled
          v-model="localProvider.role"
          hint="The role assigned to users upon first sign-in through this provider."
        />
      </CardFooter>

      <CardFooter class="justify-end">
        <UiButton variant="ghost" v-close-popup>Cancel</UiButton>
        <UiButton variant="ghost" :loading="loading" @click="submit">Submit</UiButton>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
// composition imports
import { ref, reactive } from "vue";
import { useDialogPluginComponent, extend } from "quasar";
import { editSSOProvider, addSSOProvider } from "@/ee/sso/api/sso";
import { notifySuccess } from "@/utils/notify";
import { useRoleDropdown } from "@/composables/accounts";

// components
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Tooltip from "@/components/ui/Tooltip.vue";

// types
import type { SSOProvider } from "@/ee/sso/types/sso";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

// define emits
defineEmits([...useDialogPluginComponent.emits]);

// define props
const props = defineProps<{ provider?: SSOProvider }>();

const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

const loading = ref(false);

const { roleOptions } = useRoleDropdown({ onMount: true });

const hideSecret = ref(true);
const localProvider: SSOProvider = props.provider
  ? reactive(extend({}, props.provider))
  : reactive({
      id: 0,
      name: "",
      client_id: "",
      secret: "",
      server_url: "",
      role: null,
    } as SSOProvider);

async function submit() {
  loading.value = true;

  try {
    props.provider
      ? await editSSOProvider(localProvider.id, localProvider)
      : await addSSOProvider(localProvider);
    onDialogOK();
    notifySuccess("SSO Provider was edited!");
  } catch (e) {}

  loading.value = false;
}
</script>
