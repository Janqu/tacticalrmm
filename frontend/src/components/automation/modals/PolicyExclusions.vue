<template>
  <q-dialog ref="dialog" @hide="onHide">
    <Card style="width: 50vw; max-width: 50vw">
      <q-bar>
        Policy Exclusions for {{ policy.name }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <q-form ref="form" @submit.prevent="onSubmit">
        <CardHeader>
          <tactical-dropdown
            v-model="localPolicy.excluded_clients"
            :options="clientOptions"
            label="Excluded Clients"
            outlined
            multiple
            mapOptions
            filterable
          />
        </CardHeader>
        <CardContent>
          <tactical-dropdown
            v-model="localPolicy.excluded_sites"
            :options="siteOptions"
            label="Excluded Sites"
            outlined
            multiple
            mapOptions
            filterable
          />
        </CardContent>
        <CardFooter>
          <tactical-dropdown
            v-model="localPolicy.excluded_agents"
            :options="agentOptions"
            label="Excluded Agents"
            outlined
            multiple
            mapOptions
            filterable
          />
        </CardFooter>

        <CardFooter class="justify-end">
          <UiButton variant="ghost" v-close-popup>Cancel</UiButton>
          <UiButton variant="ghost" type="submit">Save</UiButton>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script>
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import mixins from "@/mixins/mixins";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";
export default {
  name: "PolicyExclusions",
  components: {


 UiButton,

 CardHeader, CardContent, CardFooter,
 Card, TacticalDropdown ,
    Tooltip,},
  emits: ["hide", "ok", "cancel"],
  props: { policy: !Object },
  mixins: [mixins],
  data() {
    return {
      localPolicy: {
        excluded_clients: [],
        excluded_sites: [],
        excluded_agents: [],
      },
      clientOptions: [],
      siteOptions: [],
      agentOptions: [],
    };
  },
  methods: {
    onSubmit() {
      this.$axios
        .put(`automation/policies/${this.policy.id}/`, this.localPolicy)
        .then(() => {
          this.$q.loading.hide();
          this.onOk();
          this.notifySuccess("Policy exclusions added");
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    getClientsandSites() {
      this.$q.loading.show();
      this.$axios
        .get("/clients/")
        .then((r) => {
          this.clientOptions = r.data.map((client) => ({
            label: client.name,
            value: client.id,
          }));

          r.data.forEach((client) => {
            this.siteOptions.push({ category: client.name });
            client.sites.forEach((site) =>
              this.siteOptions.push({ label: site.name, value: site.id })
            );
          });
          this.$q.loading.hide();
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    getOptions() {
      this.getAgentOptions("id").then(
        (options) => (this.agentOptions = Object.freeze(options))
      );
      this.getClientsandSites();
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
  created() {
    // copy prop data locally
    this.localPolicy.id = this.policy.id;
    this.localPolicy.excluded_clients = this.policy.excluded_clients;
    this.localPolicy.excluded_sites = this.policy.excluded_sites;
    this.localPolicy.excluded_agents = this.policy.excluded_agents;

    this.getOptions();
  },
};
</script>
