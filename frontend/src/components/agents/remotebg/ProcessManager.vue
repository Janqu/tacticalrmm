<template>
  <DataTable
    dense
    :rows="processes"
    :columns="columns"
    :filter="filter ?? ''"
    row-key="id"
    :page-size="0"
    :page-size-options="[0, 50, 100]"
    sort-by="cpu_percent"
    descending
    :loading="loading"
  >
    <template #top>
      <div class="gap-4 flex flex-center items-center">
        <UiButton variant="ghost" v-if="isPolling" @click="stopPoll"><Square class="h-4 w-4" />Stop Live Refresh</UiButton>
        <UiButton variant="ghost" v-else
           @click="startPoll"><Play class="h-4 w-4" />Resume Live Refresh</UiButton>

        <div class="flex flex-center ml-4">
          <Cpu class="mr-1" />
          <div class="text-caption mr-2">
            CPU Usage:
            <span class="text-body1 text-weight-medium"
              >{{ totalCpuUsage }}%</span
            >
          </div>

          <MemoryStick class="mr-1" />
          <div class="text-caption">
            RAM Usage:
            <span class="text-body1 text-weight-medium"
              >{{ bytes2Human(totalRamUsage) }}/{{ total_ram }} GB</span
            >
          </div>
        </div>

        <div class="flex-1 min-w-0" />

        <div class="p-4 gap-2">
          <UiButton variant="default" size="icon" aria-label="remove" :disable="pollInterval === 1" @click="pollIntervalChanged('subtract')"><X class="h-4 w-4" /></UiButton>
          <UiButton variant="default" size="icon" aria-label="add" @click="pollIntervalChanged('add')"><Plus class="h-4 w-4" /></UiButton>
        </div>

        <div class="text-overline">
          <q-badge
            align="middle"
            size="sm"
            class="text-h6"
            color="blue"
            :label="pollInterval"
          />
          Refresh interval (seconds)
        </div>

        <div class="flex-1 min-w-0" />

        <Search class="h-4 w-4" />
        <Input v-model="filter" class="w-64" placeholder="Search" aria-label="Search processes" />
      </div>
    </template>
    <template #row-menu="{ row }">
      <q-menu context-menu auto-close>
        <q-list dense style="min-width: 200px">
          <q-item clickable @click="killProcess(row.pid, row.name)">
            <q-item-section side>
              <Trash2 class="h-3 w-3" />
            </q-item-section>
            <q-item-section>End Process</q-item-section>
          </q-item>
          <Separator />
          <q-item clickable>
            <q-item-section>Close</q-item-section>
          </q-item>
        </q-list>
      </q-menu>
    </template>
    <template #cell-cpu_percent="{ row }">{{ row.cpu_percent }}%</template>
    <template #cell-membytes="{ row }">{{ bytes2Human(row.membytes) }}</template>
  </DataTable>
</template>

<script>
import { ref, computed, onMounted, onBeforeUnmount } from "vue";
import {
  fetchAgent,
  fetchAgentProcesses,
  killAgentProcess,
} from "@/api/agents";
import { bytes2Human } from "@/utils/format";
import { notifySuccess } from "@/utils/notify";
import Separator from "@/components/ui/Separator.vue";
import DataTable from "@/components/ui/DataTable.vue";
import Input from "@/components/ui/Input.vue";
import { Cpu, MemoryStick, Search, Trash2 } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

const columns = [
  {
    name: "name",
    label: "Name",
    field: "name",
    align: "left",
    sortable: true,
  },
  {
    name: "cpu_percent",
    label: "CPU",
    field: "cpu_percent",
    align: "left",
    sortable: true,
    sort: (a, b) => parseFloat(b) < parseFloat(a),
  },
  {
    name: "membytes",
    label: "Memory",
    field: "membytes",
    align: "left",
    sortable: true,
  },
  {
    name: "username",
    label: "User",
    field: "username",
    align: "left",
    sortable: true,
  },
  {
    name: "pid",
    label: "PID",
    field: "pid",
    align: "left",
    sortable: true,
  },
];

export default {
  components: {
    DataTable,
    Input,




    UiButton,




    Trash2,



    Search,


    MemoryStick,

    Cpu,
    Separator,
  },
  name: "ProcessManager",
  props: {
    agent_id: !String,
  },
  setup(props) {
    // polling setup
    const pollInterval = ref(2);
    const poll = ref(null);
    const isPolling = computed(() => !!poll.value);

    function startPoll() {
      stopPoll();
      getProcesses();
      poll.value = setInterval(() => {
        getProcesses();
      }, pollInterval.value * 1000);
    }

    function stopPoll() {
      if (poll.value) {
        clearInterval(poll.value);
        poll.value = null;
      }
    }

    function pollIntervalChanged(action) {
      if (action === "add") {
        pollInterval.value++;
      } else if (action === "subtract" && pollInterval.value > 1) {
        pollInterval.value--;
      }
      if (isPolling.value) {
        startPoll();
      }
    }

    // process manager logic
    const processes = ref([]);
    const filter = ref("");
    const total_ram = ref(0);

    const loading = ref(false);

    const totalCpuUsage = computed(() => {
      if (!Array.isArray(processes.value) || processes.value.length === 0) {
        return "0.00";
      }

      const total = processes.value.reduce((acc, proc) => {
        const cpuPercent = parseFloat(proc.cpu_percent);

        if (isNaN(cpuPercent)) {
          return acc;
        }

        return acc + cpuPercent;
      }, 0);

      return total.toFixed(2);
    });

    const totalRamUsage = computed(() => {
      return processes.value.reduce((acc, proc) => acc + proc.membytes, 0);
    });

    async function getProcesses() {
      loading.value = true;
      try {
        processes.value = await fetchAgentProcesses(props.agent_id);
      } catch (error) {
        console.error(error);
      }
      loading.value = false;
    }

    async function killProcess(pid) {
      loading.value = true;
      let result = "";
      try {
        result = await killAgentProcess(props.agent_id, pid);
        notifySuccess(result);
      } catch (e) {
        console.error(error);
      }
      loading.value = false;
    }

    // lifecycle hooks
    onMounted(async () => {
      total_ram.value = (await fetchAgent(props.agent_id)).total_ram;
      startPoll();
    });

    onBeforeUnmount(() => clearInterval(poll.value));

    return {
      // reactive data
      processes,
      filter,
      total_ram,
      isPolling,
      pollInterval,
      loading,
      totalCpuUsage,
      totalRamUsage,

      // non-reactive data
      columns,

      //methods
      getProcesses,
      killProcess,
      startPoll,
      stopPoll,
      pollIntervalChanged,
      bytes2Human,
    };
  },
};
</script>
