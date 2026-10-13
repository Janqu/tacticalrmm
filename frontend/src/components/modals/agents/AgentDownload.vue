<template>
  <Card style="min-width: 70vw">
    <CardHeader class="row">
      <CardFooter class="justify-start">
        <div class="text-h6">Installation Instructions</div>
      </CardFooter>
      <div class="flex-1 min-w-0" />
      <CardFooter class="justify-end">
        <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup ><X class="h-4 w-4" /></UiButton>
      </CardFooter>
    </CardHeader>
    <CardFooter>
      <p v-if="info.plat === 'windows'" class="text-subtitle1">
        Download the installer, start it as administrator and paste the token below into the installer UI.
        The command is available for scripted installs.
      </p>
      <p v-else-if="info.plat === 'darwin'" class="text-subtitle1">
        Run the following command from a terminal
      </p>
      <p>
        <q-field outlined :color="$q.dark.isActive ? 'white' : 'black'">
          <code>{{ info.data.cmd }}</code>
        </q-field>
        <UiButton variant="ghost" @click="copyValueToClip(info.data.cmd)"><Copy class="h-4 w-4" />Copy to clipboard</UiButton>
      </p>
      <p v-if="info.data.token">
        <q-field outlined :color="$q.dark.isActive ? 'white' : 'black'">
          <code>{{ info.data.token }}</code>
        </q-field>
        <UiButton variant="ghost" @click="copyValueToClip(info.data.token)"><Copy class="h-4 w-4" />Copy token</UiButton>
      </p>
      <q-expansion-item
        switch-toggle-side
        header-class="text-primary"
        expand-separator
        label="View optional command line args"
      >
        <div class="p-1 gap-1">
          <q-badge class="text-caption mr-1" color="grey" text-color="black">
            <code>-log debug</code>
          </q-badge>
          <span>To enable verbose output during the install</span>
        </div>
        <div class="p-1 gap-1">
          <q-badge class="text-caption mr-1" color="grey" text-color="black">
            <code>-silent</code>
          </q-badge>
          <span>Do not popup any message boxes during install</span>
        </div>
        <div v-if="info.plat === 'windows'" class="p-1 gap-1">
          <q-badge class="text-caption mr-1" color="grey" text-color="black">
            <code>-cert "C:\\&lt;some folder or path&gt;\\ca.pem"</code>
          </q-badge>
          <span> To use a domain CA </span>
        </div>
        <div class="p-1 gap-1">
          <q-badge class="text-caption mr-1" color="grey" text-color="black">
            <code>-desc "Desired custom description on agent"</code>
          </q-badge>
          <span> Set agent description field during install </span>
        </div>
        <div class="p-1 gap-1">
          <q-badge class="text-caption mr-1" color="grey" text-color="black">
            <code>-proxy "http://proxyserver:port"</code>
          </q-badge>
          <span>Use a http proxy</span>
        </div>
      </q-expansion-item>
      <br />
      <p v-if="info.plat === 'windows'">
        Note: The auth token above is valid for
        {{ info.expires }} hours.<br />The installer executable itself is
        generic and can be reused for future installations.<br />If the token
        expires, simply generate a new installation command rather than
        downloading the installer again.
      </p>
      <UiButton variant="default" v-if="info.plat === 'windows'" type="a" :href="info.data.url">Download Agent</UiButton>
    </CardFooter>
  </Card>
</template>

<script>
import mixins from "@/mixins/mixins";
import { notifySuccess } from "@/utils/notify";
import { copyToClipboard } from "quasar";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";
import { Copy, X } from "lucide-vue-next";

export default {
  components: {
    Copy,
    UiButton,
    X,
    CardHeader, CardFooter,
    Card,
  },
  name: "AgentDownload",
  mixins: [mixins],
  props: ["info"],
  setup() {
    function copyValueToClip(val) {
      copyToClipboard(val).then(() => {
        notifySuccess("Copied to clipboard");
      });
    }

    return {
      copyValueToClip,
    };
  },
};
</script>
