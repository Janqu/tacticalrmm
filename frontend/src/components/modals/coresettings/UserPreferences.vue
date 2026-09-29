<template>
  <q-dialog ref="dialog" @hide="onHide" class="qdt-prefs-dialog">
    <Card class="q-dialog-plugin qdt-prefs-card" style="min-width: 680px; max-width: 90vw">
      <q-form @submit.prevent="editUserPrefs">
        <q-bar class="bg-transparent text-foreground qdt-prefs-header">
          <SlidersHorizontal class="h-4 w-4" />
          <span class="text-base font-semibold tracking-tight">
            Preferences
          </span>
          <q-space />
          <UiButton variant="ghost" size="icon" aria-label="Close" v-close-popup>
            <X class="h-4 w-4" />
          </UiButton>
        </q-bar>
        <q-separator />

        <CardHeader class="qdt-prefs-body">
          <div class="text-subtitle1 text-weight-medium q-mb-md">User Interface</div>

          <div class="qdt-pref-row">
            <label class="qdt-pref-label">Agent double-click action</label>
            <q-select
              map-options
              emit-value
              outlined
              dense
              options-dense
              v-model="agentDblClickAction"
              :options="agentDblClickOptions"
              class="qdt-pref-input"
              @update:model-value="url_action = null"
            />
          </div>

          <div v-if="agentDblClickAction === 'urlaction'" class="qdt-pref-row">
            <label class="qdt-pref-label">URL Action</label>
            <q-select
              map-options
              emit-value
              outlined
              dense
              options-dense
              v-model="url_action"
              :options="urlActions"
              class="qdt-pref-input"
            />
          </div>

          <div class="qdt-pref-row">
            <label class="qdt-pref-label">Agent table default tab</label>
            <q-select
              map-options
              emit-value
              outlined
              dense
              options-dense
              v-model="defaultAgentTblTab"
              :options="defaultAgentTblTabOptions"
              class="qdt-pref-input"
            />
          </div>

          <div class="qdt-pref-row">
            <label class="qdt-pref-label">Loading bar color</label>
            <q-select
              outlined
              dense
              options-dense
              v-model="loading_bar_color"
              :options="loadingBarColors"
              class="qdt-pref-input"
            />
          </div>

          <div class="qdt-pref-row">
            <label class="qdt-pref-label">Dashboard info color</label>
            <q-input
              outlined
              dense
              v-model="dash_info_color"
              class="qdt-pref-input qdt-pref-input--color"
            >
              <template v-slot:after>
                <Tooltip :content="&quot;Click to see color options&quot;">
                  <template #trigger>
                  <UiButton variant="ghost" size="icon" aria-label="info" @click="openURL(quasar_color_url)"><Info class="h-4 w-4" /></UiButton>
                  </template>
                </Tooltip>
              </template>
            </q-input>
          </div>

          <div class="qdt-pref-row">
            <label class="qdt-pref-label">Dashboard positive color</label>
            <q-input
              outlined
              dense
              v-model="dash_positive_color"
              class="qdt-pref-input qdt-pref-input--color"
            >
              <template v-slot:after>
                <Tooltip :content="&quot;Click to see color options&quot;">
                  <template #trigger>
                  <UiButton variant="ghost" size="icon" aria-label="info" @click="openURL(quasar_color_url)"><Info class="h-4 w-4" /></UiButton>
                  </template>
                </Tooltip>
              </template>
            </q-input>
          </div>

          <div class="qdt-pref-row">
            <label class="qdt-pref-label">Dashboard negative color</label>
            <q-input
              outlined
              dense
              v-model="dash_negative_color"
              class="qdt-pref-input qdt-pref-input--color"
            >
              <template v-slot:after>
                <Tooltip :content="&quot;Click to see color options&quot;">
                  <template #trigger>
                  <UiButton variant="ghost" size="icon" aria-label="info" @click="openURL(quasar_color_url)"><Info class="h-4 w-4" /></UiButton>
                  </template>
                </Tooltip>
              </template>
            </q-input>
          </div>

          <div class="qdt-pref-row">
            <label class="qdt-pref-label">Dashboard warning color</label>
            <q-input
              outlined
              dense
              v-model="dash_warning_color"
              class="qdt-pref-input qdt-pref-input--color"
            >
              <template v-slot:after>
                <Tooltip :content="&quot;Click to see color options&quot;">
                  <template #trigger>
                  <UiButton variant="ghost" size="icon" aria-label="info" @click="openURL(quasar_color_url)"><Info class="h-4 w-4" /></UiButton>
                  </template>
                </Tooltip>
              </template>
            </q-input>
          </div>

          <div class="qdt-pref-row">
            <label class="qdt-pref-label">Client sort</label>
            <q-select
              map-options
              emit-value
              outlined
              dense
              options-dense
              v-model="clientTreeSort"
              :options="clientTreeSortOptions"
              class="qdt-pref-input"
            />
          </div>

          <div class="qdt-pref-row">
            <label class="qdt-pref-label">Date format</label>
            <q-input
              outlined
              dense
              v-model="date_format"
              class="qdt-pref-input qdt-pref-input--color"
            >
              <template v-slot:after>
                <Tooltip :content="&quot;Click to see formatting options&quot;">
                  <template #trigger>
                  <UiButton variant="ghost" size="icon" aria-label="info" @click="
                  openURL(
                  'https://quasar.dev/quasar-utils/date-utils#format-for-display',
                  )
                  "><Info class="h-4 w-4" /></UiButton>
                  </template>
                </Tooltip>
              </template>
            </q-input>
          </div>

          <div class="qdt-pref-row qdt-pref-row--checkbox">
            <q-checkbox
              v-model="clear_search_when_switching"
              label="Clear search field when switching client/site"
            />
          </div>
        </CardHeader>

        <q-separator />
        <CardFooter class="qdt-prefs-footer row items-center justify-end">
          <UiButton
            variant="ghost"
            type="button"
            class="q-mr-sm"
            v-close-popup
          >
            Cancel
          </UiButton>
          <UiButton variant="brand" type="submit">
            <Loader2 v-if="loading" class="h-4 w-4 animate-spin" />
            <span>Save</span>
          </UiButton>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script>
import { openURL } from "quasar";
import { SlidersHorizontal, X, Loader2 } from "lucide-vue-next";
import { loadingBarColors } from "@/mixins/data";
import mixins from "@/mixins/mixins";
import UiButton from "@/components/ui/Button.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useClientsStore } from "@/stores";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";

export default {
  name: "UserPreferences",
  emits: ["hide", "ok", "cancel"],
  components: {

 CardHeader, CardFooter,
 Card, UiButton, SlidersHorizontal, X, Loader2 ,
    Tooltip,},
  mixins: [mixins],
  data() {
    return {
      loading: false,
      loadingBarColors,
      agentDblClickAction: "",
      defaultAgentTblTab: "",
      clientTreeSort: "",
      url_action: null,
      loading_bar_color: "",
      dash_info_color: "",
      dash_positive_color: "",
      dash_negative_color: "",
      dash_warning_color: "",
      urlActions: [],
      clear_search_when_switching: true,
      date_format: "",
      quasar_color_url: "https://quasar.dev/style/color-palette",
      clientTreeSortOptions: [
        {
          label: "Sort alphabetically, moving failing clients to the top",
          value: "alphafail",
        },
        {
          label: "Sort alphabetically only",
          value: "alpha",
        },
      ],
      agentDblClickOptions: [
        {
          label: "Edit Agent",
          value: "editagent",
        },
        {
          label: "Take Control",
          value: "takecontrol",
        },
        {
          label: "Remote Background",
          value: "remotebg",
        },
        {
          label: "Run URL Action",
          value: "urlaction",
        },
      ],
      defaultAgentTblTabOptions: [
        {
          label: "Servers",
          value: "server",
        },
        {
          label: "Workstations",
          value: "workstation",
        },
        {
          label: "Mixed",
          value: "mixed",
        },
      ],
    };
  },
  watch: {
    agentDblClickAction(new_value) {
      if (new_value === "urlaction") {
        this.getURLActions();
      }
    },
  },
  methods: {
    openURL(url) {
      openURL(url);
    },
    getURLActions() {
      this.$axios.get("/core/urlaction/").then((r) => {
        this.urlActions = r.data
          .filter((action) => action.action_type === "web")
          .sort((a, b) => a.name.localeCompare(b.name))
          .map((action) => ({
            label: action.name,
            value: action.id,
          }));

        if (this.urlActions.length === 0) {
          this.notifyWarning(
            "No URL Actions configured. Go to Settings > Global Settings > URL Actions",
          );
        }
      });
    },
    getUserPrefs() {
      this.$axios.get("/core/dashinfo/").then((r) => {
        this.agentDblClickAction = r.data.dbl_click_action;
        this.url_action = r.data.url_action;
        this.defaultAgentTblTab = r.data.default_agent_tbl_tab;
        this.clientTreeSort = r.data.client_tree_sort;
        this.loading_bar_color = r.data.loading_bar_color;
        this.dash_info_color = r.data.dash_info_color;
        this.dash_positive_color = r.data.dash_positive_color;
        this.dash_negative_color = r.data.dash_negative_color;
        this.dash_warning_color = r.data.dash_warning_color;
        this.clear_search_when_switching = r.data.clear_search_when_switching;
        this.date_format = r.data.date_format;
      });
    },
    editUserPrefs() {
      if (
        this.agentDblClickAction === "urlaction" &&
        this.url_action === null
      ) {
        this.notifyError("Select a URL Action");
        return;
      }
      const data = {
        agent_dblclick_action: this.agentDblClickAction,
        url_action: this.url_action,
        default_agent_tbl_tab: this.defaultAgentTblTab,
        client_tree_sort: this.clientTreeSort,
        loading_bar_color: this.loading_bar_color,
        dash_info_color: this.dash_info_color,
        dash_positive_color: this.dash_positive_color,
        dash_negative_color: this.dash_negative_color,
        dash_warning_color: this.dash_warning_color,
        clear_search_when_switching: this.clear_search_when_switching,
        date_format: this.date_format,
      };
      this.loading = true;
      this.$axios
        .patch("/accounts/users/ui/", data)
        .then(() => {
          this.notifySuccess("Preferences were saved!");
          useClientsStore().loadTree();
          this.onOk();
        })
        .finally(() => {
          this.loading = false;
        });
    },
    show() {
      this.$refs.dialog.show();
    },
    hide() {
      this.$refs.dialog.hide();
    },
    onHide() {
      this.$emit("hide");
    },
    onOk() {
      this.$emit("ok");
      this.hide();
    },
  },
  mounted() {
    this.getUserPrefs();
  },
};
</script>

<style scoped>
.qdt-prefs-card {
  border-radius: 12px;
  overflow: hidden;
}

.qdt-prefs-header {
  padding: 0.75rem 1rem;
  min-height: 52px;
}

.qdt-prefs-body {
  padding: 1.25rem;
  max-height: 70vh;
  overflow-y: auto;
}

.qdt-pref-row {
  display: flex;
  align-items: center;
  gap: 1rem;
  margin-bottom: 1rem;
}

.qdt-pref-row--checkbox {
  padding-left: 0.25rem;
}

.qdt-pref-label {
  flex: 0 0 220px;
  font-size: 0.9rem;
  font-weight: 500;
  color: rgba($qdt-anthra, 0.85);
}

body.body--dark .qdt-pref-label {
  color: rgba(255, 255, 255, 0.8);
}

.qdt-pref-input {
  flex: 1 1 auto;
  max-width: 360px;
}

.qdt-pref-input--color :deep(.q-field__control) {
  border-radius: 8px;
}

.qdt-prefs-footer {
  padding: 0.75rem 1rem;
}
</style>
