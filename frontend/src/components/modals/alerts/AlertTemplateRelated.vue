<template>
  <q-dialog ref="dialog" @hide="onHide">
    <Card style="width: 60vw">
      <q-bar>
        Assigned to {{ template.name }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <CardContent>
        <q-tabs
          v-model="tab"
          dense
          inline-label
          class="text-grey"
          active-color="primary"
          indicator-color="primary"
          align="left"
          narrow-indicator
          no-caps
        >
          <q-tab name="policies" label="Policies" />
          <q-tab name="clients" label="Clients" />
          <q-tab name="sites" label="Sites" />
        </q-tabs>

        <q-separator />
        <q-scroll-area :thumb-style="thumbStyle" style="height: 50vh">
          <q-tab-panels v-model="tab" :animated="false">
            <q-tab-panel name="policies">
              <q-list separator padding>
                <q-item v-for="policy in related.policies" :key="policy.id">
                  <q-item-section>
                    <q-item-label>{{ policy.name }}</q-item-label>
                  </q-item-section>
                </q-item>
              </q-list>
            </q-tab-panel>

            <q-tab-panel name="clients">
              <q-list separator padding>
                <q-item v-for="client in related.clients" :key="client.id">
                  <q-item-section>
                    <q-item-label>{{ client.name }}</q-item-label>
                  </q-item-section>
                </q-item>
              </q-list>
            </q-tab-panel>

            <q-tab-panel name="sites">
              <q-list separator padding>
                <q-item v-for="site in related.sites" :key="site.id">
                  <q-item-section>
                    <q-item-label>{{ site.name }}</q-item-label>
                  </q-item-section>
                </q-item>
              </q-list>
            </q-tab-panel>
          </q-tab-panels>
        </q-scroll-area>
      </CardContent>
    </Card>
  </q-dialog>
</template>

<script>import Card from "@/components/ui/Card.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import CardContent from "@/components/ui/CardContent.vue";
import UiButton from "@/components/ui/Button.vue";

export default {
  components: {


 UiButton,

 CardContent,
 Card, Tooltip },
  name: "AlertTemplateRelated",
  emits: ["hide", "ok", "cancel"],
  props: {
    template: !Object,
  },
  data() {
    return {
      tab: "policies",
      related: {},
      thumbStyle: {
        right: "2px",
        borderRadius: "5px",
        backgroundColor: "#027be3",
        width: "5px",
        opacity: 0.75,
      },
    };
  },
  methods: {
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
    this.$q.loading.show();

    this.$axios
      .get(`/alerts/templates/${this.template.id}/related/`)
      .then((r) => {
        this.$q.loading.hide();
        this.related = r.data;
      })
      .catch(() => {
        this.$q.loading.hide();
      });
  },
};
</script>
