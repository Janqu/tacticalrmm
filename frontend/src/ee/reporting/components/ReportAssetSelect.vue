<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <Card>
    <q-bar>
      Report Asset Select
      <q-space />
      <Tooltip :content="&quot;Close&quot;">
        <template #trigger>
        <UiButton variant="ghost" size="icon" aria-label="close" @click="onDialogHide" ><X class="h-4 w-4" /></UiButton>
        </template>
      </Tooltip>
    </q-bar>

    <CardHeader class="q-gutter-sm">
      <q-radio dense v-model="imageType" val="link" label="Link" />
      <q-radio dense v-model="imageType" val="asset" label="Report Asset" />
    </CardHeader>

    <CardContent v-if="imageType === 'link'">
      <q-input
        v-model="linkText"
        label="Text"
        dense
        outlined
        class="q-pb-sm"
      />
      <q-input v-model="linkUrl" label="Url" dense outlined class="q-pb-sm" />
      <q-input v-model="output" label="Output" readonly dense />
    </CardContent>
    <CardContent v-if="imageType === 'asset'" style="max-height: 50vh" class="scroll">
      <div v-if="tree.length === 0">
        No Report Assets found. Go to Reporting Manager and use the Report
        Assets button to upload
      </div>
      <q-tree
        v-else
        ref="qtree"
        :nodes="tree"
        v-model:selected="selected"
        node-key="path"
        label-key="name"
        dense
        default-expand-all
      />
    </CardContent>
    <CardFooter v-if="imageType === 'asset'">
      <q-input
        v-model="output"
        label="Selected"
        readonly
        dense
        class="q-pb-sm"
      />
    </CardFooter>
    <CardFooter>
      <q-space />
      <UiButton variant="ghost" @click="onDialogHide">Cancel</UiButton>
      <UiButton variant="ghost" @click="onDialogOK(output)">Select</UiButton>
    </CardFooter>
  </Card>
</template>

<script setup lang="ts">
import { ref, watch, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { type QTree, type QTreeNode } from "quasar";
import { useDialogComponent } from "@/composables/dialog";
import { fetchAllReportAssets } from "../api/reporting";

import { ReportTemplateType } from "../types/reporting";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

// props
const props = defineProps<{ templateType: ReportTemplateType }>();

// emits
defineEmits(["ok", "hide"]);

// dialog host setup
const { onDialogHide, onDialogOK } = useDialogComponent();

const tree = ref([] as QTreeNode<unknown>[]);

const imageType = ref("link");
const linkText = ref("");
const linkUrl = ref("");
const selected = ref("");
const output = ref("");
const qtree = ref<InstanceType<typeof QTree> | null>(null);

function formatImageLink(url: string, text: string) {
  if (props.templateType === "markdown") {
    return `![${text}](${url})`;
  } else {
    return `<img src="${url}" alt="${text}">`;
  }
}

watch([linkText, linkUrl, selected], ([newText, newLink, newSelected]) => {
  if (imageType.value === "link")
    output.value = formatImageLink(newLink, newText);
  else if (imageType.value === "asset") {
    if (newSelected) {
      const asset: QTreeNode<unknown> = qtree.value?.getNodeByKey(newSelected);
      output.value = formatImageLink(`asset://${asset.id}`, asset.name);
    }
  }
});

watch(imageType, () => {
  output.value = "";
  linkText.value = "";
  linkUrl.value = "";
  selected.value = "";
});

async function getAssets() {
  tree.value = await fetchAllReportAssets();
}

onMounted(getAssets);
</script>
