<template>
  <q-dialog ref="dialog" @hide="onHide">
    <Card class="q-dialog-plugin" style="width: 60vw">
      <q-bar>
        Edit policies assigned to {{ type }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <q-form @submit="submit">
        <CardHeader v-if="options.length > 0">
          <tactical-dropdown
            v-if="type === 'client' || type === 'site'"
            class="q-mb-md"
            v-model="selectedServerPolicy"
            :options="options"
            label="Server Policy"
            outlined
            clearable
            mapOptions
            filterable
          />
          <tactical-dropdown
            v-if="type === 'client' || type === 'site'"
            v-model="selectedWorkstationPolicy"
            :options="options"
            label="Workstation Policy"
            outlined
            clearable
            mapOptions
            filterable
          />
          <tactical-dropdown
            v-if="type === 'agent'"
            v-model="selectedAgentPolicy"
            :options="options"
            label="Policy"
            outlined
            clearable
            mapOptions
            filterable
          />

          <Tooltip :content="&quot;This {{ type }} will not inherit from higher policies&quot;">
            <template #trigger>
            <q-checkbox
            label="Block policy inheritance"
            v-model="blockInheritance" />
            </template>
          </Tooltip>
        </CardHeader>
        <CardFooter v-else>
          No Automation Policies have been setup. Go to Settings > Automation
          Manager
        </CardFooter>
        <CardFooter class="justify-end">
          <UiButton variant="ghost" v-close-popup>Cancel</UiButton>
          <UiButton variant="ghost" v-if="options.length > 0" type="submit">Submit</UiButton>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script>
import mixins from "@/mixins/mixins";
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

export default {
  name: "PolicyAdd",
  components: {


 UiButton,

 CardHeader, CardFooter,
 Card, TacticalDropdown ,
    Tooltip,},
  emits: ["hide", "ok", "cancel"],
  props: {
    object: !Object,
    type: {
      required: true,
      type: String,
      validator: function (value) {
        // The value must match one of these strings
        return ["agent", "site", "client"].includes(value);
      },
    },
  },
  mixins: [mixins],
  data() {
    return {
      selectedWorkstationPolicy: null,
      selectedServerPolicy: null,
      selectedAgentPolicy: null,
      blockInheritance: false,
      options: [],
    };
  },
  methods: {
    submit() {
      // check if data was changed
      if (this.type === "client" || this.type === "site") {
        if (
          this.object.workstation_policy === this.selectedWorkstationPolicy &&
          this.object.server_policy === this.selectedServerPolicy &&
          this.object.blockInheritance === this.blockInheritance
        ) {
          this.hide();
          return;
        }
      } else if (this.type === "agent") {
        if (
          this.object.policy === this.selectedAgentPolicy &&
          this.object.block_policy_inheritance === this.blockInheritance
        ) {
          this.hide();
          return;
        }
      } else {
        return;
      }
      this.$q.loading.show();

      let data = {};
      let url = "";
      if (this.type === "client") {
        url = `/clients/${this.object.id}/`;
        data = {
          client: {
            server_policy: this.selectedServerPolicy,
            workstation_policy: this.selectedWorkstationPolicy,
            block_policy_inheritance: this.blockInheritance,
          },
        };
      } else if (this.type === "site") {
        url = `/clients/sites/${this.object.id}/`;
        data = {
          site: {
            server_policy: this.selectedServerPolicy,
            workstation_policy: this.selectedWorkstationPolicy,
            block_policy_inheritance: this.blockInheritance,
          },
        };
      } else if (this.type === "agent") {
        url = `/agents/${this.object.agent_id}/`;
        data = {
          policy: this.selectedAgentPolicy,
          block_policy_inheritance: this.blockInheritance,
        };
      }

      this.$axios
        .put(url, data)
        .then(() => {
          this.$q.loading.hide();
          this.onOk();
          this.notifySuccess("Policies Updated Successfully!");
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    getPolicies() {
      this.$q.loading.show();
      this.$axios
        .get("/automation/policies/")
        .then((r) => {
          this.options = r.data.map((policy) => ({
            label: policy.name,
            value: policy.id,
          }));

          this.$q.loading.hide();
        })
        .catch(() => {
          this.$q.loading.hide();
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
    this.getPolicies();

    if (this.type !== "agent") {
      this.selectedServerPolicy = this.object.server_policy;
      this.selectedWorkstationPolicy = this.object.workstation_policy;
      this.blockInheritance = this.object.block_policy_inheritance;
    } else {
      this.selectedAgentPolicy = this.object.policy;
      this.blockInheritance = this.object.block_policy_inheritance;
    }
  },
};
</script>
