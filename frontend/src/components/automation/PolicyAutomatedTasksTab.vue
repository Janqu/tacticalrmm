<template>
  <div class="row">
    <div class="col-12">
      <UiButton variant="ghost" size="icon" aria-label="refresh" v-if="!!selectedPolicy" class="q-mr-sm" @click="getTasks"><RefreshCw class="h-4 w-4" /></UiButton>
      <UiButton variant="ghost" v-if="!!selectedPolicy" @click="showAddTask"><Plus class="h-4 w-4" />Add Task</UiButton>
      <DataTable
        dense
        :rows="tasks"
        :columns="columns"
        row-key="id"
        hide-pagination
        :page-size="0"
        :page-size-options="[0, 50, 100]"
        sort-by="name"
        @row-dblclick="showEditTask"
      >
        <!-- empty state -->
        <template #empty>
          <div class="full-width row flex-center q-gutter-sm">
            <span v-if="!selectedPolicy"
              >Click on a policy to see the tasks</span
            >
            <span v-else>There are no tasks added to this policy</span>
          </div>
        </template>
        <!-- header slots -->
        <template #header-enabled>
          <small>Enabled</small>
        </template>

        <template #header-smsalert>
          <Tooltip :content="&quot;SMS Alert&quot;">
            <template #trigger>
            <Smartphone class="h-[1.5em] w-[1.5em]" />
            </template>
          </Tooltip>
        </template>

        <template #header-emailalert>
          <Tooltip :content="&quot;Email Alert&quot;">
            <template #trigger>
            <Mail class="h-[1.5em] w-[1.5em]" />
            </template>
          </Tooltip>
        </template>
        <template #header-dashboardalert>
          <Tooltip :content="&quot;Dashboard Alert&quot;">
            <template #trigger>
            <Bell class="h-[1.5em] w-[1.5em]" />
            </template>
          </Tooltip>
        </template>

        <template #header-collector>
          <Tooltip :content="&quot;Collector Task&quot;">
            <template #trigger>
            <Database class="h-[1.5em] w-[1.5em]" />
            </template>
          </Tooltip>
        </template>

        <!-- cell slots -->
        <template #cell-enabled="{ row }">
          <q-checkbox
            dense
            @update:model-value="editTask(row, { enabled: !row.enabled })"
            v-model="row.enabled"
          />
        </template>

        <template #cell-smsalert="{ row }">
          <q-checkbox
            dense
            @update:model-value="editTask(row, { text_alert: !row.text_alert })"
            v-model="row.text_alert"
          />
        </template>

        <template #cell-emailalert="{ row }">
          <q-checkbox
            dense
            @update:model-value="editTask(row, { email_alert: !row.email_alert })"
            v-model="row.email_alert"
          />
        </template>

        <template #cell-dashboardalert="{ row }">
          <q-checkbox
            dense
            @update:model-value="
              editTask(row, { dashboard_alert: !row.dashboard_alert })
            "
            v-model="row.dashboard_alert"
          />
        </template>

        <template #cell-collector="{ row }">
          <Check v-if="!!row.custom_field" style="font-size: 1.3rem" />
        </template>

        <template #cell-status="{ row }">
          <span
            style="cursor: pointer; text-decoration: underline"
            @click="showStatus(row)"
            class="status-cell text-primary"
            >See Status</span
          >
        </template>

        <template #row-menu="{ row }">
          <q-menu context-menu>
            <q-list dense style="min-width: 200px">
              <q-item clickable v-close-popup @click="runTask(row)">
                <q-item-section side>
                  <Play />
                </q-item-section>
                <q-item-section>Run task now</q-item-section>
              </q-item>
              <q-item
                clickable
                v-close-popup
                @click="showEditTask(row)"
              >
                <q-item-section side>
                  <Pencil />
                </q-item-section>
                <q-item-section>Edit</q-item-section>
              </q-item>
              <q-item clickable v-close-popup @click="deleteTask(row)">
                <q-item-section side>
                  <Trash2 />
                </q-item-section>
                <q-item-section>Delete</q-item-section>
              </q-item>
              <q-separator />
              <q-item clickable v-close-popup @click="showStatus(row)">
                <q-item-section side>
                  <RefreshCw />
                </q-item-section>
                <q-item-section>Policy Status</q-item-section>
              </q-item>
              <q-separator />
              <q-item clickable v-close-popup>
                <q-item-section>Close</q-item-section>
              </q-item>
            </q-list>
          </q-menu>
        </template>
      </DataTable>
    </div>
  </div>
</template>

<script>
import mixins from "@/mixins/mixins";
import Tooltip from "@/components/ui/Tooltip.vue";
import AutomatedTaskForm from "@/components/tasks/AutomatedTaskForm.vue";
import PolicyStatus from "@/components/automation/modals/PolicyStatus.vue";
import DataTable from "@/components/ui/DataTable.vue";
import { Smartphone, Mail, Bell, Database, Play, Pencil, Trash2, RefreshCw, Check } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

export default {
  components: {
    DataTable,








 UiButton,








 Check,







 RefreshCw,






 Trash2,





 Pencil,




 Play,



 Database,


 Bell,

 Mail,
 Smartphone, Tooltip },
  name: "PolicyAutomatedTasksTab",
  mixins: [mixins],
  props: {
    selectedPolicy: !Number,
  },
  data() {
    return {
      tasks: [],
      columns: [
        { name: "enabled", align: "left", field: "enabled" },
        { name: "smsalert", field: "text_alert", align: "left" },
        { name: "emailalert", field: "email_alert", align: "left" },
        { name: "dashboardalert", field: "dashboard_alert", align: "left" },
        {
          name: "collector",
          label: "Collector",
          field: "custom_field",
          align: "left",
          sortable: true,
        },
        {
          name: "name",
          label: "Name",
          field: "name",
          align: "left",
          sortable: true,
        },
        {
          name: "schedule",
          label: "Schedule",
          field: "schedule",
          align: "left",
          sortable: true,
        },
        {
          name: "status",
          label: "More Info",
          field: "more_info",
          align: "left",
          sortable: true,
        },
        {
          name: "check_name",
          label: "Assigned Check",
          field: "check_name",
          align: "left",
          sortable: true,
        },
      ],
    };
  },
  watch: {
    selectedPolicy: function (newValue, oldValue) {
      if (newValue !== oldValue) this.getTasks();
    },
  },
  methods: {
    getTasks() {
      this.$q.loading.show();
      this.$axios
        .get(`/automation/policies/${this.selectedPolicy}/tasks/`)
        .then((r) => {
          this.tasks = r.data;
          this.$q.loading.hide();
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    editTask(task, data) {
      this.$axios
        .put(`/tasks/${task.id}/`, data)
        .then((r) => {
          this.$q.loading.hide();
          this.notifySuccess(r.data);
          this.getTasks();
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    showAddTask() {
      this.$q
        .dialog({
          component: AutomatedTaskForm,
          componentProps: {
            parent: { policy: this.selectedPolicy },
          },
        })
        .onOk(this.getTasks);
    },
    showEditTask(task) {
      this.$q
        .dialog({
          component: AutomatedTaskForm,
          componentProps: {
            task: task,
            parent: { policy: this.selectedPolicy },
          },
        })
        .onOk(this.getTasks);
    },
    showStatus(task) {
      this.$q.dialog({
        component: PolicyStatus,
        componentProps: {
          type: "task",
          item: task,
        },
      });
    },
    runTask(task) {
      if (!task.enabled) {
        this.notifyError(
          "Task cannot be run when it's disabled. Enable it first.",
        );
        return;
      }

      this.$q
        .dialog({
          title: "Are you sure?",
          message: `Run ${task.name} task`,
          cancel: true,
          persistent: true,
        })
        .onOk(() => {
          this.$q.loading.show();
          this.$axios
            .post(`/automation/tasks/${task.id}/run/`)
            .then(() => {
              this.$q.loading.hide();
              this.notifySuccess(
                "The task was initiated on all affected agents",
              );
            })
            .catch(() => {
              this.$q.loading.hide();
            });
        });
    },
    deleteTask(task) {
      this.$q
        .dialog({
          title: "Are you sure?",
          message: `Delete ${task.name} task`,
          cancel: true,
          persistent: true,
        })
        .onOk(() => {
          this.$q.loading.show();
          this.$axios
            .delete(`/tasks/${task.id}/`)
            .then(() => {
              this.getTasks();
              this.$q.loading.hide();
              this.notifySuccess("Task was deleted successfully");
            })
            .catch(() => {
              this.$q.loading.hide();
            });
        });
    },
  },
  created() {
    this.getTasks();
  },
};
</script>
