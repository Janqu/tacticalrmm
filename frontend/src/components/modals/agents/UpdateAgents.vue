<template>
  <Card>
    <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm bg-transparent text-foreground">
      <RefreshCw class="h-4 w-4" />
      <span class="text-base font-semibold tracking-tight">Update Agents</span>
      <div class="flex-1 min-w-0" />
      <UiButton variant="ghost" size="icon" aria-label="Close" v-close-popup>
        <X class="h-4 w-4" />
      </UiButton>
    </div>

    <Separator />

    <q-banner class="bg-brand text-brand-foreground">
      <template v-slot:avatar>
        <Info />
      </template>
      If agent auto update is enabled in Global Settings, agents will
      automatically self update at 35 min past the hour, every hour. Use this
      tool to manually trigger an agent update cycle.
    </q-banner>

    <p v-if="updateError" role="alert" class="px-4 text-sm text-destructive">{{ updateError }}</p>

    <CardHeader>
      Select Version
      <q-select
        square
        disable
        dense
        options-dense
        outlined
        v-model="version"
        :options="versions"
      />
    </CardHeader>

    <CardFooter v-show="version !== null">
      Select Agent
      <br />
      <Separator />

      <q-input
        v-model="search"
        dense
        outlined
        clearable
        debounce="100"
        placeholder="Search"
        class="my-2"
      >
        <template v-slot:prepend>
          <Search />
        </template>
      </q-input>

      <q-checkbox
        v-model="selectAll"
        label="Select All"
        @update:model-value="selectAllAction"
      />

      <UiButton
        v-show="group.length !== 0"
        variant="brand"
        type="button"
        class="ml-12"
        :disabled="updating"
        @click="update"
      >
        Update
      </UiButton>

      <Separator />

      <q-option-group
        v-model="group"
        :options="agentOptions"
        color="green"
        type="checkbox"
        style="max-height: 60vh; max-width: 40vw"
        class="scroll"
      />
    </CardFooter>
  </Card>
</template>

<script>
import { RefreshCw, X, Info, Search } from "lucide-vue-next";;
import mixins from "@/mixins/mixins";

import UiButton from "@/components/ui/Button.vue";
import Separator from "@/components/ui/Separator.vue";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";

export default {
  name: "UpdateAgents",
  emits: ["close"],
  mixins: [mixins],
  components: {




Search,



Info,


CardHeader, CardFooter,

Card,
Separator,UiButton, RefreshCw, X },

  data() {
    return {
      updating: false,
      updateError: "",
      versions: [],
      version: null,
      agents: [],
      group: [],
      selectAll: false,
      search: "",
    };
  },

  methods: {
    selectAllAction() {
      this.selectAll ? (this.group = this.filteredAgentIds) : (this.group = []);
    },

    getVersions() {
      this.$q.loading.show();
      this.$axios
        .get("/agents/versions/")
        .then((r) => {
          this.versions = r.data.versions;
          this.version = r.data.versions[0];
          this.agents = r.data.agents;
          this.$q.loading.hide();
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },

    async update() {
      if (this.group.length === 0 || this.updating) return;
      this.updating = true;
      this.updateError = "";
      try {
        const { data } = await this.$axios.post("/agents/update/", {
          agent_ids: this.group,
          version: this.version,
        });
        this.$emit("close");
        this.notifySuccess(
          typeof data?.queued === "number"
            ? `${data.queued} Updates beauftragt; ${data.skipped} bereits aktuell, vorgemerkt oder nicht unterstützt.`
            : "Agent-Updates wurden beauftragt.",
        );
      } catch (error) {
        this.updateError = error.response?.data?.detail ||
          "Update-Auftrag konnte nicht bestätigt werden. Bitte vorgemerkte Aktionen prüfen und erneut versuchen.";
      } finally {
        this.updating = false;
      }
    },
  },

  computed: {
    agentIds() {
      return this.agents.map((k) => k.agent_id);
    },

    filteredAgents() {
      const term = this.search?.toLowerCase().trim();

      if (!term) {
        return this.agents;
      }

      return this.agents.filter((agent) => {
        const searchableText = [
          agent.hostname,
          agent.client,
          agent.site,
          agent.agent_id,
        ]
          .join(" ")
          .toLowerCase();

        return searchableText.includes(term);
      });
    },

    filteredAgentIds() {
      return this.filteredAgents.map((agent) => agent.agent_id);
    },

    agentOptions() {
      return this.filteredAgents
        .map((agent) => ({
          label: `${agent.hostname} (${agent.client} > ${agent.site})`,
          value: agent.agent_id,
        }))
        .sort((a, b) => a.label.localeCompare(b.label));
    },
  },

  mounted() {
    this.getVersions();
  },
};
</script>
