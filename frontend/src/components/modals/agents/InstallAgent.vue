<template>
  <Card class="install-agent-dialog">
    <q-bar class="install-agent-dialog__bar bg-transparent text-foreground">
      <UserPlus class="h-4 w-4" />
      <div>
        <div class="text-base font-semibold tracking-tight">
          Agent bereitstellen
        </div>
        <div class="text-caption text-grey-7">
          Installationspaket für einen Standort vorbereiten
        </div>
      </div>
      <q-space />
      <UiButton variant="ghost" size="icon" aria-label="Close" v-close-popup>
        <X class="h-4 w-4" />
      </UiButton>
    </q-bar>
    <q-separator />
    <CardHeader class="q-pa-none">
      <q-form @submit.prevent="addAgent">
        <div class="install-agent-dialog__body">
          <section class="install-section">
            <div class="install-section__heading">
              <span class="install-section__step">1</span>
              <div>
                <strong>Ziel</strong><small>Kunde und Standort auswählen</small>
              </div>
            </div>
            <div class="install-grid install-grid--two">
              <q-select
                outlined
                dense
                options-dense
                label="Kunde"
                v-model="client"
                :options="client_options"
                @update:model-value="site = sites[0]"
              />
              <q-select
                dense
                options-dense
                outlined
                label="Standort"
                v-model="site"
                :options="sites"
              />
            </div>
          </section>

          <section class="install-section">
            <div class="install-section__heading">
              <span class="install-section__step">2</span>
              <div>
                <strong>System</strong
                ><small>Plattform und Gerätetyp festlegen</small>
              </div>
            </div>
            <div class="install-grid install-grid--four install-choices">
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
            <div class="install-grid install-grid--two install-choices q-mt-sm">
              <q-radio
                v-model="agenttype"
                val="server"
                label="Server"
                @update:model-value="power = false"
              />
              <q-radio
                v-model="agenttype"
                val="workstation"
                label="Arbeitsplatz"
              />
            </div>
          </section>

          <section class="install-section">
            <div class="install-section__heading">
              <span class="install-section__step">3</span>
              <div>
                <strong>Konfiguration</strong
                ><small>Architektur, Laufzeit und Windows-Optionen</small>
              </div>
            </div>
            <div class="install-grid install-grid--two install-config">
              <div>
                <div class="install-label">Architektur</div>
                <div class="install-choices install-choices--compact">
                  <q-radio
                    v-model="goarch"
                    :val="GOARCH_AMD64"
                    label="64 Bit"
                    v-show="
                      agentOS === 'windows' ||
                      agentOS === 'linux' ||
                      agentOS === 'freebsd'
                    "
                  />
                  <q-radio
                    v-model="goarch"
                    :val="GOARCH_AMD64"
                    label="Intel 64 Bit"
                    v-show="agentOS === 'darwin'"
                  />
                  <q-radio
                    v-model="goarch"
                    :val="GOARCH_i386"
                    label="32 Bit"
                    v-show="agentOS !== 'darwin' && agentOS !== 'freebsd'"
                  />
                  <q-radio
                    v-model="goarch"
                    :val="GOARCH_ARM64"
                    label="ARM 64 Bit"
                    v-show="agentOS === 'linux'"
                  />
                  <q-radio
                    v-model="goarch"
                    :val="GOARCH_ARM64"
                    label="Apple Silicon"
                    v-show="agentOS === 'darwin'"
                  />
                  <q-radio
                    v-model="goarch"
                    :val="GOARCH_ARM32"
                    label="ARM 32 Bit"
                    v-show="agentOS === 'linux'"
                  />
                </div>
              </div>
              <q-input
                v-model.number="expires"
                dense
                type="number"
                outlined
                label="Token-Gültigkeit (Stunden)"
                min="1"
                max="168"
                hint="Empfohlen: 24 Stunden"
              />
            </div>
            <div v-show="agentOS === 'windows'" class="install-options q-mt-md">
              <q-checkbox v-model="rdp" dense label="RDP aktivieren" />
              <Tooltip
                :content="'Enable ICMP echo requests in the local firewall'"
              >
                <template #trigger>
                  <q-checkbox v-model="ping" dense label="Ping erlauben" />
                </template>
              </Tooltip>
              <q-checkbox
                v-model="power"
                dense
                v-show="agenttype === 'workstation'"
                label="Energiesparmodus deaktivieren"
              />
            </div>
          </section>

          <section class="install-section">
            <div class="install-section__heading">
              <span class="install-section__step">4</span>
              <div>
                <strong>Installationsmethode</strong
                ><small>Wie soll der Agent bereitgestellt werden?</small>
              </div>
            </div>
            <div class="install-grid install-grid--three install-choices">
              <q-radio
                v-model="installMethod"
                val="manual"
                v-show="agentOS === 'windows'"
                label="Setup + Token"
              />
              <q-radio
                v-model="installMethod"
                val="powershell"
                v-show="agentOS === 'windows'"
                label="PowerShell"
              />
              <q-radio
                v-model="installMethod"
                val="exe"
                v-show="agentOS === 'windows'"
                label="Generierte EXE"
              />
            </div>
          </section>
        </div>
        <CardFooter class="install-agent-dialog__footer justify-end">
          <UiButton variant="ghost" type="button" v-close-popup
            >Abbrechen</UiButton
          >
          <UiButton
            variant="brand"
            type="submit"
            :disabled="loading || !client || !site"
          >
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
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";

export default {
  name: "InstallAgent",
  mixins: [mixins],
  components: {
    CardHeader,
    CardFooter,
    AgentDownload,
    UiButton,
    UserPlus,
    X,
    Loader2,
    Tooltip,
  },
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
          text = "EXE erstellen und herunterladen";
          break;
        case "powershell":
          text = "PowerShell-Skript herunterladen";
          break;
        case "manual":
          text = "Installations-Token erstellen";
          break;
        case "bash":
          text = "Linux-Skript herunterladen";
          break;
        case "freebsd":
          text = "FreeBSD-Skript herunterladen";
          break;
        case "mac":
          text = "Installationsanleitung anzeigen";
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

<style scoped>
.install-agent-dialog {
  width: min(760px, calc(100vw - 32px));
  max-width: 760px;
  max-height: min(900px, calc(100vh - 32px));
  overflow: hidden;
}

.install-agent-dialog__bar {
  min-height: 64px;
  gap: 12px;
  padding: 0 20px;
}

.install-agent-dialog__body {
  max-height: calc(100vh - 178px);
  overflow-y: auto;
  padding: 20px;
}

.install-section + .install-section {
  border-top: 1px solid color-mix(in srgb, currentColor 12%, transparent);
  margin-top: 20px;
  padding-top: 20px;
}

.install-section__heading {
  align-items: center;
  display: flex;
  gap: 10px;
  margin-bottom: 14px;
}

.install-section__heading strong,
.install-section__heading small {
  display: block;
}

.install-section__heading small {
  color: var(--q-grey-7);
  font-size: 12px;
  font-weight: 400;
  margin-top: 1px;
}

.install-section__step {
  align-items: center;
  background: color-mix(in srgb, var(--q-primary) 12%, transparent);
  border-radius: 999px;
  color: var(--q-primary);
  display: inline-flex;
  flex: 0 0 28px;
  font-size: 12px;
  font-weight: 700;
  height: 28px;
  justify-content: center;
}

.install-grid {
  display: grid;
  gap: 10px;
}

.install-grid--two {
  grid-template-columns: repeat(2, minmax(0, 1fr));
}
.install-grid--three {
  grid-template-columns: repeat(3, minmax(0, 1fr));
}
.install-grid--four {
  grid-template-columns: repeat(4, minmax(0, 1fr));
}

.install-choices :deep(.q-radio) {
  border: 1px solid color-mix(in srgb, currentColor 14%, transparent);
  border-radius: 10px;
  margin: 0;
  min-height: 44px;
  padding: 5px 10px 5px 7px;
  transition:
    background-color 120ms ease,
    border-color 120ms ease;
}

.install-choices :deep(.q-radio[aria-checked="true"]) {
  background: color-mix(in srgb, var(--q-primary) 8%, transparent);
  border-color: color-mix(in srgb, var(--q-primary) 55%, transparent);
}

.install-choices--compact {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.install-choices--compact :deep(.q-radio) {
  min-height: 40px;
}

.install-label {
  color: var(--q-grey-7);
  font-size: 12px;
  margin-bottom: 7px;
}

.install-options {
  align-items: center;
  background: color-mix(in srgb, currentColor 4%, transparent);
  border-radius: 10px;
  display: flex;
  flex-wrap: wrap;
  gap: 4px 18px;
  padding: 10px 12px;
}

.install-agent-dialog__footer {
  border-top: 1px solid color-mix(in srgb, currentColor 12%, transparent);
  gap: 8px;
  padding: 14px 20px;
}

@media (max-width: 700px) {
  .install-agent-dialog__body {
    padding: 16px;
  }
  .install-grid--two,
  .install-grid--three,
  .install-grid--four {
    grid-template-columns: 1fr;
  }
  .install-config {
    gap: 16px;
  }
}
</style>
