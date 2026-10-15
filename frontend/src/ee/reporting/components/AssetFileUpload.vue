<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <Card>
    <q-bar>
      File Upload
      <q-space />
      <Tooltip :content="&quot;Close&quot;">
        <template #trigger>
        <UiButton variant="ghost" size="icon" aria-label="close" @click="onDialogHide" ><X class="h-4 w-4" /></UiButton>
        </template>
      </Tooltip>
    </q-bar>
    <div class="q-pa-md column items-start q-gutter-y-md">
      <q-file
        v-model="files"
        label="Select files"
        outlined
        multiple
        :clearable="!loading"
        style="width: 400px"
      >
        <template #file="{ file }">
          <Tooltip :content="(file.name)">
            <template #trigger>
            <q-chip class="full-width q-my-xs" square>
              <q-avatar>
                <File />
              </q-avatar>

              <div class="ellipsis relative-position">
                {{ file.name }}
              </div>

            </q-chip>
            </template>
          </Tooltip>
        </template>
      </q-file>
    </div>
    <CardFooter class="justify-end">
      <UiButton variant="ghost" @click="onDialogHide" >Cancel</UiButton>
      <UiButton variant="ghost" :loading="loading" @click="upload">Upload</UiButton>
    </CardFooter>
  </Card>
</template>

<script lang="ts" setup>
// composition imports
import { ref } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useDialogComponent } from "@/composables/dialog";
import { uploadAssets } from "../api/reporting";
import { notifySuccess } from "@/utils/notify";
import CardFooter from "@/components/ui/CardFooter.vue";
import Card from "@/components/ui/Card.vue";
import { File } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

// emits
defineEmits(["ok", "hide"]);

// props
const props = defineProps<{ parentPath: string }>();

// dialog setup
const { onDialogOK, onDialogHide } = useDialogComponent();

const files = ref<File[]>([]);
const loading = ref(false);

async function upload() {
  loading.value = true;

  let formData = new FormData();
  files.value.forEach((file) => {
    formData.append(file.name, file);
  });

  try {
    const result = await uploadAssets(formData, props.parentPath);
    notifySuccess("Files uploaded successfully");
    onDialogOK({ files: files.value, response: result });
  } finally {
    loading.value = false;
  }
}
</script>
