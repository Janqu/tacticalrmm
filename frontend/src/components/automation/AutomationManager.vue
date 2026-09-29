<template>
  <q-dialog ref="dialog" @hide="onHide">
    <div class="q-dialog-plugin" style="width: 90vw; max-width: 90vw">
      <Card>
        <q-bar>
          <UiButton variant="ghost" size="icon" aria-label="refresh" ref="refresh" @click="refresh" class="q-mr-sm"><RefreshCw class="h-4 w-4" /></UiButton>Automation Manager
          <q-space />
          <Tooltip :content="&quot;Close&quot;">
            <template #trigger>
            <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
            </template>
          </Tooltip>
        </q-bar>
        <CardHeader>
          <div class="q-gutter-sm">
            <UiButton variant="ghost" @click="showAddPolicyForm"><Plus class="h-4 w-4" />New</UiButton>
            <UiButton variant="ghost" @click="showPolicyOverview"><Eye class="h-4 w-4" />Policy Overview</UiButton>
          </div>
          <div class="scroll" style="min-height: 35vh; max-height: 35vh">
            <q-table
              :table-class="{
                'table-bgcolor': !$q.dark.isActive,
                'table-bgcolor-dark': $q.dark.isActive,
              }"
              class="tabs-tbl-sticky"
              :rows="policies"
              :columns="columns"
              v-model:pagination="pagination"
              :rows-per-page-options="[0]"
              dense
              row-key="id"
              binary-state-sort
              hide-pagination
              virtual-scroll
              no-data-label="No Policies"
            >
                <!-- header slots -->             <template v-slot:header-cell-active="props">
                <q-th :props="props" auto-width>
                  <Tooltip :content="&quot;Enable Policy&quot;">
                    <template #trigger>
                    <Power class="h-[1.5em] w-[1.5em]" />
                    </template>
                  </Tooltip>
                </q-th>
              </template>

              <template v-slot:header-cell-enforced="props">
                <q-th :props="props" auto-width>
                  <Tooltip>
                    <template #trigger>
                    <Shield class="h-[1.5em] w-[1.5em]" />
                    </template>
                  </Tooltip>
                </q-th>
              </template>

                <!-- body slots -->             <template v-slot:body="props">
                <q-tr
                  :props="props"
                  class="cursor-pointer"
                  :class="rowSelectedClass(props.row.id, selectedPolicy)"
                  @click="selectedPolicy = props.row"
                  @contextmenu="selectedPolicy = props.row"
                  @dblclick="showEditPolicyForm(props.row)"
                >
                    <!-- context menu -->                 <q-menu context-menu>
                    <q-list dense style="min-width: 200px">
                      <q-item
                        clickable
                        v-close-popup
                        @click="showEditPolicyForm(props.row)"
                      >
                        <q-item-section side>
                          <Pencil />
                        </q-item-section>
                        <q-item-section>Edit</q-item-section>
                      </q-item>

                      <q-item
                        clickable
                        v-close-popup
                        @click="showCopyPolicyForm(props.row)"
                      >
                        <q-item-section side>
                          <Copy />
                        </q-item-section>
                        <q-item-section>Copy</q-item-section>
                      </q-item>

                      <q-item
                        clickable
                        v-close-popup
                        @click="deletePolicy(props.row)"
                      >
                        <q-item-section side>
                          <Trash2 />
                        </q-item-section>
                        <q-item-section>Delete</q-item-section>
                      </q-item>

                      <q-separator></q-separator>

                      <q-item
                        clickable
                        v-close-popup
                        @click="showRelations(props.row)"
                      >
                        <q-item-section side>
                          <GitBranch />
                        </q-item-section>
                        <q-item-section>Show Relations</q-item-section>
                      </q-item>

                      <q-item
                        clickable
                        v-close-popup
                        @click="showPolicyExclusions(props.row)"
                      >
                        <q-item-section side>
                          <Sliders />
                        </q-item-section>
                        <q-item-section>Policy Exclusions</q-item-section>
                      </q-item>

                      <q-item
                        clickable
                        v-close-popup
                        @click="showPatchPolicyForm(props.row)"
                      >
                        <q-item-section side>
                          <RefreshCw />
                        </q-item-section>
                        <q-item-section>{{
                          patchPolicyText(props.row)
                        }}</q-item-section>
                      </q-item>

                      <q-item
                        clickable
                        v-close-popup
                        @click="showAlertTemplateAdd(props.row)"
                      >
                        <q-item-section side>
                          <AlertTriangle />
                        </q-item-section>
                        <q-item-section>{{
                          alertTemplateText(props.row)
                        }}</q-item-section>
                      </q-item>

                      <q-separator></q-separator>

                      <q-item clickable v-close-popup>
                        <q-item-section>Close</q-item-section>
                      </q-item>
                    </q-list>
                  </q-menu>
                    <!-- enabled checkbox -->                 <q-td>
                    <q-checkbox
                      dense
                      @update:model-value="toggleCheckbox(props.row, 'Active')"
                      v-model="props.row.active"
                    />
                  </q-td>
                    <!-- enforced checkbox -->                 <q-td>
                    <q-checkbox
                      dense
                      @update:model-value="
                        toggleCheckbox(props.row, 'Enforced')
                      "
                      v-model="props.row.enforced"
                    />
                  </q-td>
                  <q-td>
                    {{ props.row.name }}
                    <q-chip
                      v-if="props.row.default_server_policy"
                      color="primary"
                      text-color="white"
                      size="sm"
                      >Default Server</q-chip
                    >
                    <q-chip
                      v-if="props.row.default_workstation_policy"
                      color="primary"
                      text-color="white"
                      size="sm"
                      >Default Workstation</q-chip
                    >
                  </q-td>
                  <q-td>{{ props.row.desc }}</q-td>
                  <q-td>
                    <span
                      style="cursor: pointer; text-decoration: underline"
                      class="text-primary"
                      @click="showRelations(props.row)"
                      >{{ `Show Relations (${props.row.agents_count})` }}</span
                    >
                  </q-td>
                  <q-td>
                    <span
                      style="cursor: pointer; text-decoration: underline"
                      class="text-primary"
                      @click="showPolicyExclusions(props.row)"
                      >{{
                        `Show Policy Exclusions (${
                          props.row.excluded_agents.length +
                          props.row.excluded_clients.length +
                          props.row.excluded_sites.length
                        })`
                      }}</span
                    >
                  </q-td>
                  <q-td>
                    <span
                      style="cursor: pointer; text-decoration: underline"
                      class="text-primary"
                      @click="showPatchPolicyForm(props.row)"
                      >{{ patchPolicyText(props.row) }}</span
                    >
                  </q-td>
                  <q-td>
                    <span
                      style="cursor: pointer; text-decoration: underline"
                      class="text-primary"
                      @click="showAlertTemplateAdd(props.row)"
                      >{{ alertTemplateText(props.row) }}</span
                    >
                  </q-td>
                  <q-td>
                    <Tooltip :content="&quot;Create a copy of this policy&quot;">
                      <template #trigger>
                      <Copy class="h-[1.5em] w-[1.5em]" @click="showCopyPolicyForm(props.row)" />
                      </template>
                    </Tooltip>
                  </q-td>
                </q-tr>
              </template>
            </q-table>
          </div>
        </CardHeader>

        <CardFooter>
          <q-tabs
            v-model="subtab"
            dense
            inline-label
            class="text-grey"
            active-color="primary"
            indicator-color="primary"
            align="left"
            narrow-indicator
            no-caps
          >
            <q-tab name="checks" icon="fas fa-check-double" label="Checks" />
            <q-tab name="tasks" icon="fas fa-tasks" label="Tasks" />
          </q-tabs>
          <q-separator />
          <q-tab-panels v-model="subtab" :animated="false">
            <q-tab-panel name="checks">
              <div class="scroll" style="min-height: 25vh; max-height: 25vh">
                <PolicyChecksTab
                  v-if="!!selectedPolicy"
                  :selectedPolicy="selectedPolicy.id"
                />
              </div>
            </q-tab-panel>
            <q-tab-panel name="tasks">
              <div class="scroll" style="min-height: 25vh; max-height: 25vh">
                <PolicyAutomatedTasksTab
                  v-if="!!selectedPolicy"
                  :selectedPolicy="selectedPolicy.id"
                />
              </div>
            </q-tab-panel>
          </q-tab-panels>
        </CardFooter>
      </Card>
    </div>
  </q-dialog>
</template>

<script>
import mixins from "@/mixins/mixins";
import DialogWrapper from "@/components/ui/DialogWrapper.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import PolicyForm from "@/components/automation/modals/PolicyForm.vue";
import PolicyOverview from "@/components/automation/PolicyOverview.vue";
import RelationsView from "@/components/automation/modals/RelationsView.vue";
import PatchPolicyForm from "@/components/modals/agents/PatchPolicyForm.vue";
import AlertTemplateAdd from "@/components/modals/alerts/AlertTemplateAdd.vue";
import PolicyExclusions from "@/components/automation/modals/PolicyExclusions.vue";
import PolicyChecksTab from "@/components/automation/PolicyChecksTab.vue";
import PolicyAutomatedTasksTab from "@/components/automation/PolicyAutomatedTasksTab.vue";
import { useClientsStore } from "@/stores";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import { Power, Shield, Pencil, Copy, Trash2, GitBranch, Sliders, RefreshCw, AlertTriangle } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

export default {
  name: "AutomationManager",
  emits: ["hide", "ok", "cancel"],
  components: {











 UiButton,










 AlertTriangle,









 RefreshCw,








 Sliders,







 GitBranch,






 Trash2,





 Copy,




 Pencil,



 Shield,


 Power,

 CardHeader, CardFooter,
 Card, PolicyChecksTab, PolicyAutomatedTasksTab ,
    Tooltip,},
  mixins: [mixins],
  data() {
    return {
      subtab: "checks",
      policies: [],
      selectedPolicy: null,
      columns: [
        { name: "active", label: "Active", field: "active", align: "left" },
        {
          name: "enforced",
          label: "Enforced",
          field: "enforced",
          align: "left",
        },
        {
          name: "name",
          label: "Name",
          field: "name",
          align: "left",
          sortable: true,
        },
        {
          name: "desc",
          label: "Description",
          field: "desc",
          align: "left",
        },
        {
          name: "relations",
          label: "Relations",
          field: "relations",
          align: "left",
        },
        {
          name: "exclusions",
          label: "Exclusions",
          align: "left",
        },
        {
          name: "winupdatepolicy",
          label: "Patch Policy",
          field: "winupdatepolicy",
          align: "left",
        },
        {
          name: "alert_template",
          label: "Alert Template",
          field: "alert_template",
          align: "left",
        },
        {
          name: "actions",
          label: "Actions",
          field: "actions",
          align: "left",
        },
      ],
      pagination: {
        rowsPerPage: 0,
        sortBy: "name",
        descending: true,
      },
    };
  },
  methods: {
    getPolicies() {
      this.$q.loading.show();
      this.$axios
        .get("/automation/policies/")
        .then((r) => {
          this.policies = r.data;
          this.$q.loading.hide();
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    clearRow() {
      this.selectedPolicy = null;
    },
    refresh() {
      this.getPolicies();
      this.clearRow();
    },
    deletePolicy(policy) {
      this.$q
        .dialog({
          title: "Delete policy?",
          cancel: true,
          ok: { label: "Delete", color: "negative" },
        })
        .onOk(() => {
          this.$q.loading.show();
          this.$axios
            .delete(`/automation/policies/${policy.id}/`)
            .then(() => {
              this.refresh();
              this.$q.loading.hide();
              this.notifySuccess("Policy was deleted!");
              useClientsStore().loadTree();
            })
            .catch(() => {
              this.$q.loading.hide();
            });
        });
    },
    showRelations(policy) {
      this.$q.dialog({
        component: RelationsView,
        componentProps: {
          policy: policy,
        },
      });
    },
    showPolicyOverview() {
      this.$q.dialog({
        component: PolicyOverview,
      });
    },
    showAddPolicyForm() {
      this.$q
        .dialog({
          component: PolicyForm,
        })
        .onOk(() => {
          this.refresh();
        });
    },
    showCopyPolicyForm(policy) {
      this.$q
        .dialog({
          component: PolicyForm,
          componentProps: {
            copyPolicy: policy,
          },
        })
        .onOk(() => {
          this.refresh();
        });
    },
    showEditPolicyForm(policy) {
      this.$q
        .dialog({
          component: PolicyForm,
          componentProps: {
            policy: policy,
          },
        })
        .onOk(() => {
          this.refresh();
        });
    },
    showAlertTemplateAdd(policy) {
      this.$q
        .dialog({
          component: AlertTemplateAdd,
          componentProps: {
            type: "policy",
            object: policy,
          },
        })
        .onOk(() => {
          this.refresh();
        });
    },
    showPatchPolicyForm(policy) {
      this.$q
        .dialog({
          component: DialogWrapper,
          componentProps: {
            title:
              policy.winupdatepolicy.length > 0
                ? "Edit Patch Policy"
                : "Add Patch Policy",
            vuecomponent: PatchPolicyForm,
            componentProps: {
              policy: policy,
            },
          },
        })
        .onOk(() => {
          this.refresh();
        });
    },
    showPolicyExclusions(policy) {
      this.$q
        .dialog({
          component: PolicyExclusions,
          componentProps: {
            policy: policy,
          },
        })
        .onOk(() => {
          this.refresh();
        });
    },
    toggleCheckbox(policy, type) {
      this.$q.loading.show();
      let text = "";

      const data = {
        id: policy.id,
        name: policy.name,
        desc: policy.desc,
      };

      if (type === "Active") {
        text = !policy.active
          ? "Policy enabled successfully"
          : "Policy disabled successfully";
        data["active"] = !policy.active;
      } else if (type === "Enforced") {
        text = !policy.enforced
          ? "Policy enforced successfully"
          : "Policy enforcement disabled";
        data["enforced"] = !policy.enforced;
      }

      this.$axios
        .put(`/automation/policies/${data.id}/`, data)
        .then(() => {
          this.refresh();
          this.$q.loading.hide();
          this.notifySuccess(text);
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    patchPolicyText(policy) {
      return policy.winupdatepolicy.length > 0
        ? "Modify Patch Policy"
        : "Create Patch Policy";
    },
    alertTemplateText(policy) {
      return policy.alert_template
        ? "Modify Alert Template"
        : "Assign Alert Template";
    },
    rowSelectedClass(id, selectedPolicy) {
      if (selectedPolicy && selectedPolicy.id === id)
        return this.$q.dark.isActive ? "highlight-dark" : "highlight";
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
  },
  mounted() {
    this.getPolicies();
  },
};
</script>
