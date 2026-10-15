<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card style="width: 60vw; max-width: 90vw; min-height: 40vh">
      <q-bar>
        Connected Social Accounts for {{ user.username }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup ><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <DataTable
        dense
        row-key="id"
        :rows="user.social_accounts"
        :columns="columns"
        :loading="loading"
        :page-size="0"
        :page-size-options="[0, 25, 50]"
        class="px-3 pb-3"
        empty-message="Keine verknüpften Konten"
      >
        <template #cell-last_login="{ row }">{{ formatDate(row.last_login) }}</template>
        <template #cell-date_joined="{ row }">{{ formatDate(row.date_joined) }}</template>
        <template #cell-action="{ row }">
          <UiButton variant="destructive" size="sm" @click="removeSSOAccount(row)">Disconnect</UiButton>
        </template>
      </DataTable>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
// composition imports
import { ref } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useDialogPluginComponent, useQuasar, type QTableColumn } from "quasar";
import { disconnectSSOAccount } from "@/ee/sso/api/sso";
import { notifySuccess } from "@/utils/notify";
import { useAuthStore } from "@/stores/auth";
import { formatDate } from "@/utils/format";

//types
import type { SSOAccount, SSOUser } from "../types/sso";
import Card from "@/components/ui/Card.vue";
import UiButton from "@/components/ui/Button.vue";
import DataTable from "@/components/ui/DataTable.vue";

const columns: QTableColumn[] = [
  {
    name: "display",
    label: "Display Name",
    field: "display",
    align: "left",
    sortable: true,
  },
  {
    name: "provider",
    label: "Provider",
    field: "provider",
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
    name: "date_joined",
    label: "Date Joined",
    field: "date_joined",
    align: "left",
    sortable: true,
  },
  {
    name: "action",
    label: "",
    field: "action",
    align: "left",
    sortable: true,
  },
];

// emits
defineEmits([...useDialogPluginComponent.emits]);

// props
const props = defineProps<{
  user: SSOUser;
}>();

const { dialogRef, onDialogHide } = useDialogPluginComponent();
const $q = useQuasar();
const auth = useAuthStore();

const loading = ref(false);

function removeSSOAccount(account: SSOAccount) {
  $q.dialog({
    title: `Disconnect social account: ${account.display}?`,
    cancel: true,
    ok: { label: "Delete", color: "negative" },
  }).onOk(async () => {
    loading.value = true;
    try {
      await disconnectSSOAccount(account.provider, account.uid);
      notifySuccess("Social account disconnected successfully");
      if (
        auth.username === props.user.username &&
        auth.ssoLoginProvider === account.provider
      ) {
        await auth.logout();
      }
    } finally {
      loading.value = false;
      onDialogHide();
    }
  });
}
</script>
