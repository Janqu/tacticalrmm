<template>
  <q-dialog ref="dialog" @hide="onHide">
    <Card class="q-dialog-plugin" style="min-width: 80vw; min-height: 65vh; overflow-x: hidden">
      <q-bar>
        <UiButton variant="ghost" size="icon" aria-label="refresh" @click="getChartData" class="q-mr-sm"><RefreshCw class="h-4 w-4" /></UiButton>
        {{ title }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <div class="row">
        <span v-if="!showChart" class="q-pa-md">No Data</span>
        <q-space />
        <q-select
          v-model="timeFilter"
          emit-value
          map-options
          style="width: 200px"
          :options="timeFilterOptions"
          outlined
          dense
          class="q-pr-md q-pt-md"
          @update:model-value="getChartData"
        />
      </div>
      <div v-if="showChart" class="q-pt-md q-px-md">
        <LineChart
          :series="chartSeries"
          :name="seriesName"
          :height="chartHeight"
          :y-min="yMin"
          :y-max="yMax"
        />
      </div>
    </Card>
  </q-dialog>
</template>
<script>
import LineChart from "@/components/ui/LineChart.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import Card from "@/components/ui/Card.vue";
import UiButton from "@/components/ui/Button.vue";

export default {
  name: "CheckGraph",
  emits: ["hide", "ok", "cancel"],
  components: {


    UiButton,

    Card,
    LineChart,
  
    Tooltip,},
  props: {
    check: !Object,
  },
  data() {
    return {
      history: [],
      timeFilter: 1,
      timeFilterOptions: [
        { value: 1, label: "Last 24 Hours" },
        { value: 7, label: "Last 7 Days" },
        { value: 30, label: "Last 30 Days" },
        { value: 0, label: "Everything" },
      ],
    };
  },
  computed: {
    title() {
      return this.check.readable_desc + " history";
    },
    showChart() {
      return !this.$q.loading.isActive && this.history.length > 0;
    },
    seriesName() {
      if (this.check.check_type === "cpuload") return "CPU Load";
      else if (this.check.check_type === "memory") return "Memory Usage";
      else if (this.check.check_type === "diskspace")
        return "Disk Space Remaining";
      else if (this.check.check_type === "script") return "Script Results";
      else if (this.check.check_type === "eventlog") return "Status";
      else if (this.check.check_type === "winsvc") return "Status";
      else if (this.check.check_type === "ping") return "Status";
      else return "";
    },
    isPercentCheck() {
      return (
        this.check.check_type === "cpuload" ||
        this.check.check_type === "memory" ||
        this.check.check_type === "diskspace"
      );
    },
    yMin() {
      return this.isPercentCheck ? 0 : -1;
    },
    yMax() {
      return this.isPercentCheck ? 100 : 2;
    },
    chartHeight() {
      return 400;
    },
    chartSeries() {
      return this.history.map((p) => ({
        x: new Date(p.x).getTime(),
        y: p.y,
      }));
    },
  },
  methods: {
    getChartData() {
      this.$q.loading.show();

      this.$axios
        .patch(`/checks/${this.check.check_result.id}/history/`, {
          timeFilter: this.timeFilter,
        })
        .then((r) => {
          this.history = Object.freeze(r.data);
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
  },
  mounted() {
    this.getChartData();
  },
};
</script>
