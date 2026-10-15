<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card style="width: 60vw; max-width: 90vw; min-height: 40vh">
      <q-bar>
        User Sessions for {{ user.username }}
        <div class="flex-1"></div>
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup ><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <DataTable
        dense
        row-key="id"
        :rows="sessions"
        :columns="columns"
        :loading="loading"
        :page-size="0"
        :page-size-options="[0, 25, 50]"
        class="px-3 pb-3"
        empty-message="Keine aktiven Sitzungen"
      >
        <template #top>
          <div class="flex items-center justify-end px-3 pt-3">
            <UiButton variant="destructive" size="sm" @click="removeAllSessions">Remove All Sessions</UiButton>
          </div>
        </template>
        <template #cell-created="{ row }">{{ formatDate(row.created) }}</template>
        <template #cell-expiry="{ row }">{{ formatDate(row.expiry) }}</template>
        <template #cell-action="{ row }">
          <UiButton variant="destructive" size="sm" @click="removeSession(row)">Disconnect</UiButton>
        </template>
      </DataTable>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
// composition imports
import { onMounted, ref } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useDialogPluginComponent, useQuasar } from "quasar";
import { notifySuccess } from "@/utils/notify";
import { formatDate } from "@/utils/format";
import {
  fetchUserSessions,
  deleteAllUserSessions,
  deleteUserSession,
} from "@/api/accounts";

//types
import type { SSOUser } from "@/ee/sso/types/sso";
import type { AuthToken } from "@/types/accounts";
import Card from "@/components/ui/Card.vue";
import DataTable from "@/components/ui/DataTable.vue";
import UiButton from "@/components/ui/Button.vue";

const columns = [
  {
    name: "created",
    label: "Created",
    field: "created",
    align: "left",
    sortable: true,
  },
  {
    name: "expiry",
    label: "Expires",
    field: "expiry",
    align: "left",
    sortable: true,
  },
  {
    name: "action",
    label: "",
    field: "action",
    align: "left",
    sortable: false,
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

const sessions = ref([] as AuthToken[]);
const loading = ref(false);

function removeSession(token: AuthToken) {
  $q.dialog({
    title: `Disconnect session for ${token.user}?`,
    message: "This user will be signed out immediately.",
    cancel: true,
    ok: { label: "Delete", color: "negative" },
  }).onOk(async () => {
    loading.value = true;
    try {
      await deleteUserSession(token.digest);
      notifySuccess("Login session deleted successfully");
    } finally {
      loading.value = false;
      await getSessions();
    }
  });
}

function removeAllSessions() {
  $q.dialog({
    title: `Disconnect all sessions for ${props.user.username}?`,
    cancel: true,
    ok: { label: "Delete", color: "negative" },
  }).onOk(async () => {
    loading.value = true;
    try {
      await deleteAllUserSessions(props.user.id);
      notifySuccess("Login sessions deleted successfully");
    } finally {
      loading.value = false;
      onDialogHide();
    }
  });
}

async function getSessions() {
  sessions.value = await fetchUserSessions(props.user.id);
}

onMounted(getSessions);
</script>
