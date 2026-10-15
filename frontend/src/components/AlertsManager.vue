<template>
  <q-dialog ref="dialog" @hide="onHide">
    <div class="q-dialog-plugin" style="width: 90vw; max-width: 90vw">
      <Card>
        <q-bar>
          <UiButton variant="ghost" size="icon" aria-label="refresh" ref="refresh" @click="refresh" class="q-mr-sm"><RefreshCw class="h-4 w-4" /></UiButton>Alerts Manager
          <q-space />
          <Tooltip :content="&quot;Close&quot;">
            <template #trigger>
            <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
            </template>
          </Tooltip>
        </q-bar>
        <div class="q-pa-sm" style="min-height: 65vh; max-height: 65vh">
          <div class="q-gutter-sm">
            <UiButton variant="ghost" ref="new" @click="showAddTemplateModal"><Plus class="h-4 w-4" />New</UiButton>
          </div>
          <DataTable
            dense
            :rows="templates"
            :columns="columns"
            row-key="id"
            hide-pagination
            :page-size="0"
            :page-size-options="[0, 50, 100]"
            sort-by="name"
            descending
            empty-message="No Alert Templates"
            :row-class="(row) => rowSelectedClass(row.id, selectedTemplate)"
            @row-click="selectedTemplate = $event"
            @row-contextmenu="(row) => (selectedTemplate = row)"
            @row-dblclick="showEditTemplateModal"
          >
            <!-- header slots -->
            <template #header-is_active>
              <Tooltip :content="&quot;Enable Template&quot;">
                <template #trigger>
                <Power class="h-[1.5em] w-[1.5em]" />
                </template>
              </Tooltip>
            </template>
            <template #header-agent_settings>
              <Tooltip :content="&quot;Has agent alert settings&quot;">
                <template #trigger>
                <Server class="h-[1.5em] w-[1.5em]" />
                </template>
              </Tooltip>
            </template>
            <template #header-check_settings>
              <Tooltip :content="&quot;Has check alert settings&quot;">
                <template #trigger>
                <CheckCheck class="h-[1.5em] w-[1.5em]" />
                </template>
              </Tooltip>
            </template>
            <template #header-task_settings>
              <Tooltip :content="&quot;Has task alert settings&quot;">
                <template #trigger>
                <ListChecks class="h-[1.5em] w-[1.5em]" />
                </template>
              </Tooltip>
            </template>

            <!-- cell slots -->
            <template #cell-is_active="{ row }">
              <q-checkbox
                dense
                @update:model-value="toggleEnabled(row)"
                v-model="row.is_active"
              />
            </template>
            <template #cell-agent_settings="{ row }">
              <Check class="h-4 w-4 text-primary" v-if="row.agent_settings" />
            </template>
            <template #cell-check_settings="{ row }">
              <Check class="h-4 w-4 text-primary" v-if="row.check_settings" />
            </template>
            <template #cell-task_settings="{ row }">
              <Check class="h-4 w-4 text-primary" v-if="row.task_settings" />
            </template>
            <template #cell-name="{ row }">
              {{ row.name }}
              <q-chip
                v-if="row.default_template"
                color="primary"
                text-color="white"
                size="sm"
                >Default</q-chip
              >
            </template>
            <template #cell-applied_to="{ row }">
              <span
                style="cursor: pointer; text-decoration: underline"
                class="text-primary"
                @click="showTemplateApplied(row)"
                >Show where template is applied ({{ row.applied_count }})</span
              >
            </template>
            <template #cell-alert_exclusions="{ row }">
              <span
                style="cursor: pointer; text-decoration: underline"
                class="text-primary"
                @click="showAlertExclusions(row)"
                >Alert Exclusions ({{
                  row.excluded_agents.length +
                  row.excluded_clients.length +
                  row.excluded_sites.length
                }})</span
              >
            </template>

            <template #row-menu="{ row }">
              <q-menu context-menu>
                <q-list dense style="min-width: 200px">
                  <q-item
                    clickable
                    v-close-popup
                    @click="showEditTemplateModal(row)"
                  >
                    <q-item-section side>
                      <Pencil />
                    </q-item-section>
                    <q-item-section>Edit</q-item-section>
                  </q-item>
                  <q-item
                    clickable
                    v-close-popup
                    @click="deleteTemplate(row)"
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
                    @click="showAlertExclusions(row)"
                  >
                    <q-item-section side>
                      <Sliders />
                    </q-item-section>
                    <q-item-section>Alert Exclusions</q-item-section>
                  </q-item>

                  <q-separator></q-separator>

                  <q-item clickable v-close-popup>
                    <q-item-section>Close</q-item-section>
                  </q-item>
                </q-list>
              </q-menu>
            </template>
          </DataTable>
        </div>
      </Card>
    </div>
  </q-dialog>
</template>

<script>
import mixins from "@/mixins/mixins";
import Tooltip from "@/components/ui/Tooltip.vue";
import AlertTemplateForm from "@/components/modals/alerts/AlertTemplateForm.vue";
import AlertExclusions from "@/components/modals/alerts/AlertExclusions.vue";
import AlertTemplateRelated from "@/components/modals/alerts/AlertTemplateRelated.vue";
import { useConfigStore } from "@/stores";
import Card from "@/components/ui/Card.vue";
import DataTable from "@/components/ui/DataTable.vue";
import { Power, Server, CheckCheck, ListChecks, Pencil, Trash2, Sliders, Check } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

export default {
  components: {
    DataTable,








 UiButton,








 Check,







 Sliders,






 Trash2,





 Pencil,




 ListChecks,



 CheckCheck,


 Server,

 Power,
 Card, Tooltip },
  name: "AlertsManager",
  mixins: [mixins],
  emits: ["hide", "ok", "cancel"],
  data() {
    return {
      selectedTemplate: null,
      templates: [],
      columns: [
        {
          name: "is_active",
          label: "Active",
          field: "is_active",
          align: "left",
        },
        {
          name: "agent_settings",
          label: "Agent Settings",
          field: "agent_settings",
        },
        {
          name: "check_settings",
          label: "Check Settings",
          field: "check_settings",
        },
        {
          name: "task_settings",
          label: "Task Settings",
          field: "task_settings",
        },
        { name: "name", label: "Name", field: "name", align: "left" },
        {
          name: "applied_to",
          label: "Applied To",
          field: "applied_to",
          align: "left",
        },
        {
          name: "alert_exclusions",
          label: "Alert Exclusions",
          field: "alert_exclusions",
          align: "left",
        },
        {
          name: "action_name",
          label: "Failure Action",
          field: "action_name",
          align: "left",
        },
        {
          name: "resolved_action_name",
          label: "Resolved Action",
          field: "resolved_action_name",
          align: "left",
        },
      ],
    };
  },
  methods: {
    getTemplates() {
      this.$q.loading.show();
      this.$axios
        .get("alerts/templates/")
        .then((r) => {
          this.templates = r.data;
          this.$q.loading.hide();
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    clearRow() {
      this.selectedTemplate = null;
    },
    refresh() {
      useConfigStore().refreshDashboard();
      this.getTemplates();
      this.clearRow();
    },
    deleteTemplate(template) {
      this.$q
        .dialog({
          title: `Delete alert template ${template.name}?`,
          cancel: true,
          ok: { label: "Delete", color: "negative" },
        })
        .onOk(() => {
          this.$q.loading.show();
          this.$axios
            .delete(`alerts/templates/${template.id}/`)
            .then(() => {
              this.refresh();
              this.$q.loading.hide();
              this.notifySuccess(
                `Alert template ${template.name} was deleted!`,
              );
            })
            .catch(() => {
              this.$q.loading.hide();
            });
        });
    },
    showEditTemplateModal(template) {
      this.$q
        .dialog({
          component: AlertTemplateForm,
          componentProps: {
            alertTemplate: template,
          },
        })
        .onOk(() => {
          this.refresh();
        });
    },
    showAddTemplateModal() {
      this.clearRow();
      this.$q
        .dialog({
          component: AlertTemplateForm,
        })
        .onOk(() => {
          this.refresh();
        });
    },
    showAlertExclusions(template) {
      this.$q
        .dialog({
          component: AlertExclusions,
          componentProps: {
            template: template,
          },
        })
        .onOk(() => {
          this.refresh();
        });
    },
    showTemplateApplied(template) {
      this.$q.dialog({
        component: AlertTemplateRelated,
        componentProps: {
          template: template,
        },
      });
    },
    toggleEnabled(template) {
      let text = !template.is_active
        ? "Template enabled successfully"
        : "Template disabled successfully";

      const data = {
        id: template.id,
        is_active: !template.is_active,
      };

      this.$axios.put(`alerts/templates/${template.id}/`, data).then(() => {
        this.notifySuccess(text);
        useConfigStore().refreshDashboard();
      });
    },
    rowSelectedClass(id, selectedTemplate) {
      if (selectedTemplate && selectedTemplate.id === id)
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
    this.getTemplates();
  },
};
</script>
