<template>
  <Card style="min-width: 400px">
    <CardHeader class="row">
      <CardFooter class="justify-start">
        <div class="text-h6">Server Maintenance</div>
      </CardFooter>
      <q-space />
      <CardFooter class="justify-end">
        <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup ><X class="h-4 w-4" /></UiButton>
      </CardFooter>
    </CardHeader>
    <CardContent>
      <q-form @submit.prevent="submit">
        <CardContent>
          <q-select
            :rules="[(val) => !!val || '*Required']"
            outlined
            options-dense
            label="Actions"
            v-model="action"
            :options="actions"
            emit-value
            map-options
            @update:model-value="clear"
          />
        </CardContent>

        <CardFooter v-if="action === 'prune_db'">
          <Tooltip :content="&quot;Removes agent check results&quot;">
            <template #trigger>
            <q-checkbox v-model="prune_tables" val="audit_logs" label="Audit Log" />
            </template>
          </Tooltip>
          <Tooltip :content="&quot;Removes completed pending actions&quot;">
            <template #trigger>
            <q-checkbox
            v-model="prune_tables"
            val="pending_actions"
            label="Pending Actions" />
            </template>
          </Tooltip>
          <Tooltip :content="&quot;Removes all alerts&quot;">
            <template #trigger>
            <q-checkbox v-model="prune_tables" val="alerts" label="Alerts" />
            </template>
          </Tooltip>
        </CardFooter>

        <CardFooter class="justify-start">
          <UiButton variant="default" type="submit" class="full-width">Submit</UiButton>
        </CardFooter>
      </q-form>
    </CardContent>
  </Card>
</template>

<script>
import mixins from "@/mixins/mixins";

import Tooltip from "@/components/ui/Tooltip.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";
export default {
  components: {

 UiButton,
 CardHeader, CardContent, CardFooter, Tooltip },
  name: "ServerMaintenance",
  mixins: [mixins],
  data() {
    return {
      action: null,
      prune_tables: [],
      actions: [
        {
          label: "Reload Nats Configuration",
          value: "reload_nats",
        },
        {
          label: "Remove Orphaned Tasks",
          value: "rm_orphaned_tasks",
        },
        {
          label: "Prune DB Tables",
          value: "prune_db",
        },
      ],
    };
  },
  methods: {
    clear() {
      this.prune_tables = [];
    },
    submit() {
      this.$q.loading.show();

      let data = {
        action: this.action,
        prune_tables: this.prune_tables,
      };

      this.$axios
        .post("core/servermaintenance/", data)
        .then((r) => {
          this.$q.loading.hide();
          this.notifySuccess(r.data);
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
  },
};
</script>
