<template>
  <div class="p-4">
                          
    <div class="text-subtitle2">Auto Approval</div>
    <Separator />
    <CardContent class="row">
      <div class="col-3">Severity</div>
      <div class="col-4"></div>
      <div class="col-5">Action</div>
    </CardContent>
    <CardContent class="row">
      <div class="col-3">Critical:</div>
      <div class="col-4"></div>
      <Select class="col-5" v-model="winupdatepolicy.critical" :options="severityOptions" />
    </CardContent>
    <CardContent class="row">
      <div class="col-3">Important:</div>
      <div class="col-4"></div>
      <Select class="col-5" v-model="winupdatepolicy.important" :options="severityOptions" />
    </CardContent>
    <CardContent class="row">
      <div class="col-3">Moderate:</div>
      <div class="col-4"></div>
      <Select class="col-5" v-model="winupdatepolicy.moderate" :options="severityOptions" />
    </CardContent>
    <CardContent class="row">
      <div class="col-3">Low:</div>
      <div class="col-4"></div>
      <Select class="col-5" v-model="winupdatepolicy.low" :options="severityOptions" />
    </CardContent>
    <CardContent class="row">
      <div class="col-3">Other:</div>
      <div class="col-4"></div>
      <Select class="col-5" v-model="winupdatepolicy.other" :options="severityOptions" />
    </CardContent>
                                  
    <div class="text-subtitle2">Installation Schedule</div>
    <Separator />
    <CardContent class="row">
      <div class="col-3">Schedule Frequency:</div>
      <div class="col-4"></div>
      <Select class="col-5" v-model="winupdatepolicy.run_time_frequency" :options="frequencyOptions" />
    </CardContent>
    <CardContent class="row" v-if="winupdatepolicy.run_time_frequency === 'monthly'">
      <div class="col-3">Day of month to run:</div>
      <div class="col-4"></div>
      <Select
        v-show="winupdatepolicy.run_time_frequency !== 'inherit'"
        class="col-5"
        v-model="winupdatepolicy.run_time_day"
        :options="monthDays"
      />
    </CardContent>
    <CardContent class="row" v-show="winupdatepolicy.run_time_frequency !== 'inherit'">
      <div class="col-3">Scheduled Time:</div>
      <div class="col-4"></div>
      <Select class="col-5" v-model="winupdatepolicy.run_time_hour" :options="timeOptions" />
    </CardContent>
    <CardContent v-if="winupdatepolicy.run_time_frequency === 'daily'" v-show="winupdatepolicy.run_time_frequency !== 'inherit'">
      <div class="gap-2">
        <Checkbox
          v-for="day in weekdayOptions"
          :key="day.value"
          :label="day.label"
          :model-value="(winupdatepolicy.run_time_days || []).includes(day.value)"
          @update:model-value="(checked) => toggleRunTimeDay(day.value, checked)"
        />
      </div>
    </CardContent>
                                      
    <div class="text-subtitle2">Reboot After Installation</div>
    <Separator />
    <CardContent class="row">
      <div class="col-3"></div>
      <div class="col-4"></div>
      <Select class="col-5" v-model="winupdatepolicy.reboot_after_install" :options="rebootOptions" />
    </CardContent>
                           
    <div class="text-subtitle2">Failed Patches</div>
    <Separator />
    <CardContent class="row" v-if="!policy">
      <div class="col-5">
        <Checkbox v-model="winupdatepolicy.reprocess_failed_inherit" label="Inherit failed patch settings" />
      </div>
    </CardContent>
    <CardContent class="row" v-show="!winupdatepolicy.reprocess_failed_inherit">
      <div class="col-5">
        <Checkbox v-model="winupdatepolicy.reprocess_failed" label="Reprocess failed patches" />
      </div>

      <div class="col-3">
        <label class="space-y-1 text-sm">
          <span>Times</span>
          <Input
            v-model.number="winupdatepolicy.reprocess_failed_times"
            type="number"
            min="1"
            required
          />
        </label>
      </div>
      <div class="col-3"></div>
      <Checkbox
        v-model="winupdatepolicy.email_if_fail"
        label="Send an email when patch installation fails"
      />
    </CardContent>
    <CardFooter v-if="policy" class="justify-start">
      <UiButton variant="default" @click="submit">Submit</UiButton>
      <UiButton variant="default" @click="$emit('hide')">Cancel</UiButton>
      <div class="flex-1 min-w-0" />
      <UiButton variant="destructive" v-if="editing" @click="deletePolicy(winupdatepolicy)">Remove Policy</UiButton>
    </CardFooter>
  </div>
</template>

<script>
import { scheduledTimes, monthDays } from "@/mixins/data";
import mixins from "@/mixins/mixins";
import Separator from "@/components/ui/Separator.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import UiButton from "@/components/ui/Button.vue";
import Input from "@/components/ui/Input.vue";
import Select from "@/components/ui/Select.vue";
import Checkbox from "@/components/ui/Checkbox.vue";

export default {
  components: {
    UiButton,
    Input,
    Select,
    Checkbox,
    CardContent, CardFooter,
    Separator,
  },
  name: "PatchPolicyForm",
  emits: ["close", "hide"],
  props: {
    policy: Object,
    agent: Object,
  },
  mixins: [mixins],
  data() {
    return {
      editing: true,
      winupdatepolicy: {},
      defaultWinUpdatePolicy: {
        critical: "ignore",
        important: "ignore",
        moderate: "ignore",
        low: "ignore",
        other: "ignore",
        run_time_hour: 3,
        run_time_frequency: "daily",
        run_time_days: [],
        run_time_day: 1,
        reboot_after_install: "never",
        reprocess_failed_inherit: false,
        reprocess_failed: false,
        reprocess_failed_times: 5,
        email_if_fail: false,
      },
      severityOptions: [
        { label: "Manual", value: "manual" },
        { label: "Approve", value: "approve" },
        { label: "Ignore", value: "ignore" },
      ],
      frequencyOptions: [
        { label: "Daily/Weekly", value: "daily" },
        { label: "Monthly", value: "monthly" },
      ],
      rebootOptions: [
        { label: "Never", value: "never" },
        { label: "When Required", value: "required" },
        { label: "Always", value: "always" },
      ],
      timeOptions: scheduledTimes,
      monthDays,
      weekdayOptions: [
        { label: "Monday", value: 0 },
        { label: "Tuesday", value: 1 },
        { label: "Wednesday", value: 2 },
        { label: "Thursday", value: 3 },
        { label: "Friday", value: 4 },
        { label: "Saturday", value: 5 },
        { label: "Sunday", value: 6 },
      ],
    };
  },
  methods: {
    toggleRunTimeDay(day, checked) {
      const next = new Set(this.winupdatepolicy.run_time_days || []);
      if (checked) next.add(day);
      else next.delete(day);
      this.winupdatepolicy.run_time_days = Array.from(next).sort((a, b) => a - b);
    },
    submit() {
      this.$q.loading.show();

      // modifying patch policy in automation manager
      if (this.policy) {
        // editing patch policy
        if (this.editing) {
          this.$axios
            .put(
              `/automation/patchpolicy/${this.winupdatepolicy.id}/`,
              this.winupdatepolicy
            )
            .then(() => {
              this.$q.loading.hide();
              this.$emit("close");
              this.notifySuccess("Patch policy was edited successfully!");
            })
            .catch(() => {
              this.$q.loading.hide();
            });
        } else {
          // adding patch policy
          this.$axios
            .post("/automation/patchpolicy/", this.winupdatepolicy)
            .then(() => {
              this.$q.loading.hide();
              this.$emit("close");
              this.notifySuccess("Patch policy was created successfully!");
            })
            .catch(() => {
              this.$q.loading.hide();
            });
        }
      }
    },
    deletePolicy(policy) {
      this.$q
        .dialog({
          title: "Delete patch policy?",
          cancel: true,
          ok: { label: "Delete", color: "negative" },
        })
        .onOk(() => {
          this.$q.loading.show();
          this.$axios
            .delete(`/automation/patchpolicy/${policy.id}/`)
            .then(() => {
              this.$q.loading.hide();
              this.$emit("close");
              this.notifySuccess("Patch policy was deleted successfully!");
            })
            .catch(() => {
              this.$q.loading.hide();
            });
        });
    },
  },
  mounted() {
    if (this.policy && this.policy.winupdatepolicy[0]) {
      this.winupdatepolicy = this.policy.winupdatepolicy[0];
      this.editing = true;
    } else if (this.policy) {
      this.winupdatepolicy = this.defaultWinUpdatePolicy;
      this.winupdatepolicy.policy = this.policy.id;
      this.editing = false;
    } else if (this.agent) {
      this.winupdatepolicy = this.agent.winupdatepolicy[0];

      // add agent inherit options
      this.severityOptions.push({ label: "Inherit", value: "inherit" });
      this.frequencyOptions.push({ label: "Inherit", value: "inherit" });
      this.rebootOptions.push({ label: "Inherit", value: "inherit" });
    }
  },
};
</script>
