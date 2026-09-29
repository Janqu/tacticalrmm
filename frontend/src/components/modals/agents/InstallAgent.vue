<template>
  <Card style="min-width: 35vw">
    <q-bar class="bg-transparent text-foreground">
      <UserPlus class="h-4 w-4" />
      <span class="text-base font-semibold tracking-tight">Add an agent</span>
      <q-space />
      <UiButton variant="ghost" size="icon" aria-label="Close" v-close-popup>
        <X class="h-4 w-4" />
      </UiButton>
    </q-bar>
    <q-separator />
    <CardHeader>
      <q-form @submit.prevent="addAgent">
        <CardContent class="q-gutter-sm">
          <q-select
            outlined
            dense
            options-dense
            label="Client"
            v-model="client"
            :options="client_options"
            @update:model-value="site = sites[0]"
          />
        </CardContent>
        <CardContent class="q-gutter-sm">
          <q-select
            dense
            options-dense
            outlined
            label="Site"
            v-model="site"
            :options="sites"
          />
        </CardContent>
        <CardContent>
          <div class="q-gutter-sm">
            <q-radio
              v-model="agentOS"
              val="windows"
              label="Windows"
              @update:model-value="
                installMethod = 'manual';
                goarch = GOARCH_AMD64;
              "
            />
            <q-radio
              v-model="agentOS"
              val="linux"
              label="Linux"
              @update:model-value="
                installMethod = 'bash';
                goarch = GOARCH_AMD64;
              "
            />
            <q-radio
              v-model="agentOS"
              val="darwin"
              label="macOS"
              @update:model-value="
                installMethod = 'mac';
                goarch = GOARCH_AMD64;
              "
            />
            <q-radio
              v-model="agentOS"
              val="freebsd"
              label="FreeBSD / OPNsense"
              @update:model-value="
                installMethod = 'freebsd';
                goarch = GOARCH_AMD64;
              "
            />
          </div>
        </CardContent>
        <CardContent>
          <div class="q-gutter-sm">
            <q-radio
              v-model="agenttype"
              val="server"
              label="Server"
              @update:model-value="power = false"
            />
            <q-radio
              v-model="agenttype"
              val="workstation"
              label="Workstation"
            />
          </div>
        </CardContent>
        <CardContent>
          <div class="q-gutter-sm">
            <q-input
              v-model.number="expires"
              dense
              type="number"
              filled
              label="Token expiration (hours)"
              style="max-width: 200px"
              stack-label
            />
          </div>
        </CardContent>
        <CardContent v-show="agentOS === 'windows'">
          <div class="q-gutter-sm">
            <q-checkbox v-model="rdp" dense label="Enable RDP" />
            <Tooltip :content="&quot;Enable ICMP echo requests in the local firewall&quot;">
              <template #trigger>
              <q-checkbox v-model="ping" dense label="Enable Ping" />
              </template>
            </Tooltip>
            <q-checkbox
              v-model="power"
              dense
              v-show="agenttype === 'workstation'"
              label="Disable sleep/hibernate"
            />
          </div>
        </CardContent>
        <CardContent>
          Arch
          <div class="q-gutter-sm">
            <q-radio
              v-model="goarch"
              :val="GOARCH_AMD64"
              label="64 bit"
              v-show="
                agentOS === 'windows' ||
                agentOS === 'linux' ||
                agentOS === 'freebsd'
              "
            />
            <q-radio
              v-model="goarch"
              :val="GOARCH_AMD64"
              label="Intel 64 bit"
              v-show="agentOS === 'darwin'"
            />
            <q-radio
              v-model="goarch"
              :val="GOARCH_i386"
              label="32 bit"
              v-show="agentOS !== 'darwin' && agentOS !== 'freebsd'"
            />
            <q-radio
              v-model="goarch"
              :val="GOARCH_ARM64"
              label="ARM 64 bit"
              v-show="agentOS === 'linux'"
            />
            <q-radio
              v-model="goarch"
              :val="GOARCH_ARM64"
              label="Apple Silicon (M-Series)"
              v-show="agentOS === 'darwin'"
            />
            <q-radio
              v-model="goarch"
              :val="GOARCH_ARM32"
              label="ARM 32 bit"
              v-show="agentOS === 'linux'"
            />
          </div>
        </CardContent>
        <CardFooter>
          Installation Method
          <div class="q-gutter-sm">
            <q-radio
              v-model="installMethod"
              val="manual"
              v-show="agentOS === 'windows'"
              label="Standard EXE"
            />
            <q-radio
              v-model="installMethod"
              val="powershell"
              v-show="agentOS === 'windows'"
              label="Powershell"
            />
            <q-radio
              v-model="installMethod"
              val="exe"
              v-show="agentOS === 'windows'"
              label="Generated EXE"
            />
          </div>
        </CardFooter>
        <CardFooter class="q-px-md q-py-md justify-end">
          <UiButton variant="brand" type="submit">
            <Loader2 v-if="loading" class="h-4 w-4 animate-spin" />
            <span>{{ installButtonText }}</span>
          </UiButton>
        </CardFooter>
      </q-form>
    </CardHeader>
    <q-dialog v-model="showAgentDownload">
      <AgentDownload :info="info" @close="showAgentDownload = false" />
    </q-dialog>
  </Card>
</template>

<script>
import { UserPlus, X, Loader2 } from "lucide-vue-next";
import mixins from "@/mixins/mixins";
import AgentDownload from "@/components/modals/agents/AgentDownload.vue";
import UiButton from "@/components/ui/Button.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { getBaseUrl } from "@/boot/axios";
import {
  GOARCH_AMD64,
  GOARCH_i386,
  GOARCH_ARM64,
  GOARCH_ARM32,
} from "@/constants/constants";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";

export default {
  name: "InstallAgent",
  mixins: [mixins],
  components: {
 CardHeader, CardContent, CardFooter, AgentDownload, UiButton, UserPlus, X, Loader2 ,
    Tooltip,},
  props: {
    sitepk: Number,
  },
  data() {
    return {
      GOARCH_AMD64: GOARCH_AMD64,
      GOARCH_i386: GOARCH_i386,
      GOARCH_ARM64: GOARCH_ARM64,
      GOARCH_ARM32: GOARCH_ARM32,
      client_options: [],
      client: null,
      site: null,
      agenttype: "server",
      expires: 24,
      power: false,
      rdp: false,
      ping: false,
      loading: false,
      showAgentDownload: false,
      info: {},
      installMethod: "manual",
      goarch: GOARCH_AMD64,
      agentOS: "windows",
    };
  },
  methods: {
    getClients() {
      this.$q.loading.show();
      this.$axios
        .get("/clients/")
        .then((r) => {
          this.client_options = this.formatClientOptions(r.data);
          if (this.sitepk !== undefined && this.sitepk !== null) {
            this.client_options.forEach((client) => {
              let site = client.sites.find((site) => site.id === this.sitepk);

              if (site !== undefined) {
                this.client = client;
                this.site = { value: site.id, label: site.name };
              }
            });
          } else {
            this.client = this.client_options[0];
            this.site = this.sites[0];
          }
          this.$q.loading.hide();
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    addAgent() {
      const api = getBaseUrl();
      const clientStripped = this.client.label
        .replace(/\s/g, "")
        .toLowerCase()
        .replace(/([^a-zA-Z0-9]+)/g, "");
      const siteStripped = this.site.label
        .replace(/\s/g, "")
        .toLowerCase()
        .replace(/([^a-zA-Z0-9]+)/g, "");

      const fileName = `trmm-${clientStripped}-${siteStripped}-${this.agenttype}-${this.goarch}.exe`;

      const data = {
        installMethod: this.installMethod,
        client: this.client.value,
        site: this.site.value,
        expires: this.expires,
        agenttype: this.agenttype,
        power: this.power ? 1 : 0,
        rdp: this.rdp ? 1 : 0,
        ping: this.ping ? 1 : 0,
        goarch: this.goarch,
        api,
        fileName,
        plat: this.agentOS,
      };

      if (this.installMethod === "manual" || this.installMethod === "mac") {
        this.$axios.post("/agents/installer/", data).then((r) => {
          this.info = {
            expires: this.expires,
            data: r.data,
            goarch: this.goarch,
            plat: this.agentOS,
          };
          this.showAgentDownload = true;
        });
      } else if (this.installMethod === "exe") {
        this.$q
          .dialog({
            title: "Warning",
            style: {
              width: "40vw",
              maxWidth: "50vw",
            },
            message: `
              This installation method may trigger Antivirus (AV), Windows SmartScreen, or Untrusted Publisher warnings.<br><br>
              We strongly recommend using the Standard EXE or PowerShell installer instead.<br><br>
              This method may also expose your environment to the risk of unauthorized or unexpected agents appearing. Please read <a target="_blank" rel="noopener noreferrer" href="https://docs.tacticalrmm.com/faq/#help-ive-been-hacked-and-there-are-weird-agents-appearing-in-my-tactical-rmm">this guidance</a> before continuing.<br><br>
              Proceed only if you understand and accept these risks.
              `,
            color: "negative",
            ok: {
              label: "Yes, continue",
              color: "negative",
              unelevated: true,
            },
            cancel: {
              label: "Cancel",
              color: "grey",
            },
            persistent: true,
            html: true,
          })
          .onOk(() => {
            this.$q.loading.show({ message: "Generating executable..." });
            this.$axios
              .post("/agents/installer/", data, { responseType: "blob" })
              .then((r) => {
                this.$q.loading.hide();
                const blob = new Blob([r.data], {
                  type: "application/vnd.microsoft.portable-executable",
                });
                let link = document.createElement("a");
                link.href = window.URL.createObjectURL(blob);
                link.download = fileName;
                link.click();
                this.showDLMessage();
              })
              .catch(() => {
                this.$q.loading.hide();
              });
          });
      } else if (
        this.installMethod === "powershell" ||
        this.installMethod === "bash" ||
        this.installMethod === "freebsd"
      ) {
        this.$q.loading.show();
        let ext = this.installMethod === "powershell" ? "ps1" : "sh";
        const scriptName = `rmm-${clientStripped}-${siteStripped}-${this.agenttype}.${ext}`;
        this.$axios
          .post("/agents/installer/", data, { responseType: "blob" })
          .then(({ data }) => {
            this.$q.loading.hide();
            const blob = new Blob([data], { type: "text/plain" });
            let link = document.createElement("a");
            link.href = window.URL.createObjectURL(blob);
            link.download = scriptName;
            link.click();
            if (this.installMethod === "powershell") this.showDLMessage();
          })
          .catch(() => {
            this.$q.loading.hide();
          });
      }
    },
    showDLMessage() {
      this.$q.dialog({
        message: `Installer for ${this.client.label}, ${this.site.label} (${this.agenttype}) will now be downloaded.
              You may reuse this installer for ${this.expires} hours before it expires. No command line arguments are needed.`,
      });
    },
  },
  computed: {
    sites() {
      return !!this.client ? this.formatSiteOptions(this.client.sites) : [];
    },
    installButtonText() {
      let text;
      switch (this.installMethod) {
        case "exe":
          text = "Generate and download exe";
          break;
        case "powershell":
          text = "Download powershell script";
          break;
        case "manual":
          text = "Show installation instructions";
          break;
        case "bash":
          text = "Download linux install script";
          break;
        case "freebsd":
          text = "Download FreeBSD/OPNsense install script";
          break;
        case "mac":
          text = "Show installation instructions";
          break;
      }

      return text;
    },
  },
  mounted() {
    this.getClients();
  },
};
</script>
