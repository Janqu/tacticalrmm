<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <div>
    <div class="row">
      <div class="text-subtitle2">SSO Providers</div>
      <q-space />
      <UiButton variant="default" size="sm" text-color="black" @click="addSSOProvider" :disable="!ssoSettings.sso_enabled"><Plus class="h-4 w-4" /><q-tooltip v-if="!ssoSettings.sso_enabled" class="text-caption"
          >Enable SSO in the settings to allow adding a provider.</q-tooltip
        ></UiButton>
    </div>
    <q-separator />
    <DataTable
      dense
      :rows="providers"
      :columns="columns"
      :visible-columns="visibleColumns"
      sort-by="name"
      descending
      row-key="id"
      hide-pagination
      :page-size="0"
      :page-size-options="[0, 50, 100]"
      empty-message="No OIDC Providers added yet"
      :loading="loading"
      row-class="cursor-pointer"
      @row-dblclick="editSSOProvider"
    >
      <template #top>
        <UiButton variant="default" @click="openSSOSettings">SSO Settings</UiButton>
      </template>

      <!-- context menu -->
      <template #row-menu="{ row }">
        <q-menu context-menu>
          <q-list dense style="min-width: 200px">
            <q-item
              clickable
              v-close-popup
              @click="editSSOProvider(row)"
            >
              <q-item-section side>
                <Pencil />
              </q-item-section>
              <q-item-section>Edit</q-item-section>
            </q-item>
            <q-item
              clickable
              v-close-popup
              @click="deleteSSOProvider(row)"
            >
              <q-item-section side>
                <Trash2 />
              </q-item-section>
              <q-item-section>Delete</q-item-section>
            </q-item>

            <q-separator></q-separator>

            <!-- callback url -->
            <q-item
              clickable
              v-close-popup
              @click="getCallbackURL(row.callback_url)"
            >
              <q-item-section side>
                <FileText />
              </q-item-section>
              <q-item-section>Copy Callback URL</q-item-section>
            </q-item>

            <!-- javascript origin url (used by google oauth) -->
            <q-item
              clickable
              v-close-popup
              @click="getCallbackURL(row.javascript_origin_url)"
            >
              <q-item-section side>
                <FileText />
              </q-item-section>
              <q-item-section
                >Copy Authorized JavaScript origin</q-item-section
              >
            </q-item>

            <q-separator></q-separator>

            <q-item clickable v-close-popup>
              <q-item-section>Close</q-item-section>
            </q-item>
          </q-list>
        </q-menu>
      </template>

      <!-- name -->
      <template #cell-name="{ row }">
        <Tooltip :content="row.name">
          <template #trigger>
            <span>{{ truncateText(row.name, 25) }}</span>
          </template>
        </Tooltip>
      </template>

      <!-- server_url -->
      <template #cell-server_url="{ row }">
        <Tooltip :content="row.server_url">
          <template #trigger>
            <span>{{ truncateText(row.server_url, 20) }}</span>
          </template>
        </Tooltip>
      </template>

      <!-- client_id -->
      <template #cell-client_id="{ row }">
        <Tooltip :content="row.client_id">
          <template #trigger>
            <span>{{ truncateText(row.client_id, 20) }}</span>
          </template>
        </Tooltip>
      </template>

      <!-- callback url action -->
      <template #cell-callback_url="{ row }">
        <Tooltip :content="&quot;Copy Callback URL to Clipboard&quot;">
          <template #trigger>
            <Copy class="h-4 w-4" @click="getCallbackURL(row.callback_url)" />
          </template>
        </Tooltip>
      </template>
    </DataTable>
  </div>
</template>

<script setup lang="ts">
// composition imports
import { computed, ref, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { QTableColumn, useQuasar, copyToClipboard } from "quasar";
import { openDialog } from "@/composables/dialog";
import {
  fetchSSOProviders,
  removeSSOProvider,
  fetchSSOSettings,
} from "@/ee/sso/api/sso";
import { notifySuccess } from "@/utils/notify";
import { truncateText } from "@/utils/format";

// ui imports
import SSOProvidersForm from "@/ee/sso/components/SSOProvidersForm.vue";

// types
import { type SSOProvider, SSOSettingsType } from "@/ee/sso/types/sso";
import SSOSettings from "@/ee/sso/components/SSOSettings.vue";
import { useConfigStore } from "@/stores";
import DataTable from "@/components/ui/DataTable.vue";
import { Pencil, Trash2, FileText, Copy } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

// setup quasar
const $q = useQuasar();

// setup vuew store
const loading = ref(false);
const providers = ref([] as SSOProvider[]);
const ssoSettings = ref({} as SSOSettingsType);

const columns: QTableColumn[] = [
  {
    name: "name",
    label: "Name",
    field: "name",
    align: "left",
    sortable: true,
  },
  {
    name: "server_url",
    label: "Server Url",
    field: "server_url",
    align: "left",
    sortable: true,
  },
  {
    name: "client_id",
    label: "Client ID",
    field: "client_id",
    align: "left",
    sortable: true,
  },
  {
    name: "callback_url",
    label: "Callback URL",
    field: "callback_url",
    align: "left",
    sortable: false,
  },
  {
    name: "javascript_origin_url",
    label: "Javascript Origin URL",
    field: "javascript_origin_url",
    align: "left",
    sortable: false,
  },
];

const visibleColumns = computed(() => {
  return columns
    .map((column) => column.name)
    .filter((name) => name !== "javascript_origin_url");
});

async function getSSOSettings() {
  try {
    ssoSettings.value = await fetchSSOSettings();
  } catch (e) {
    console.error(e);
  }
}

async function getSSOProviders() {
  loading.value = true;
  try {
    providers.value = await fetchSSOProviders();
  } catch (e) {
    console.error(e);
  }
  loading.value = false;
}

function addSSOProvider() {
  openDialog(SSOProvidersForm, {
    width: "35vw",
    persistent: true,
  }).onOk(getSSOProviders);
}

function editSSOProvider(provider: SSOProvider) {
  openDialog(SSOProvidersForm, {
    width: "35vw",
    persistent: true,
    componentProps: {
      provider: provider,
    },
  }).onOk(getSSOProviders);
}

function deleteSSOProvider(provider: SSOProvider) {
  $q.dialog({
    title: `Delete SSO Provider: ${provider.name}?`,
    cancel: true,
    ok: { label: "Delete", color: "negative" },
  }).onOk(async () => {
    loading.value = true;
    try {
      await removeSSOProvider(provider.id);
      await getSSOProviders();
      notifySuccess(`SSO Provider: ${provider.name} was deleted!`);
    } catch (e) {
      console.error(e);
    }
    loading.value = false;
  });
}

function getCallbackURL(url: string) {
  copyToClipboard(url).then(() => {
    notifySuccess("URL copied!");
  });
}

function openSSOSettings() {
  openDialog(SSOSettings, {
    width: "50",
  }).onOk((updatedSSOSettings: SSOSettingsType) => {
    useConfigStore().blockLocalUserLogon = updatedSSOSettings.block_local_user_logon;
    ssoSettings.value = { ...updatedSSOSettings };
  });
}

onMounted(async () => {
  await getSSOSettings();
  await getSSOProviders();
});
</script>
