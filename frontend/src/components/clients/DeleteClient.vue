<template>
  <Card class="q-dialog-plugin">
    <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm bg-transparent text-foreground">
      <Trash2 class="h-4 w-4" />
      <span class="text-base font-semibold tracking-tight">
        Delete {{ object.name }}
      </span>
      <div class="flex-1 min-w-0" />
      <UiButton variant="ghost" size="icon" aria-label="Close" @click="onDialogHide">
        <X class="h-4 w-4" />
      </UiButton>
    </div>
    <Separator />
    <form @submit.prevent="submit">
      <CardHeader v-if="siteOptions.length === 0">
        There are no valid sites to move agents to. Add another site and try
        again
      </CardHeader>
      <CardFooter v-if="siteOptions.length > 0">
        <tactical-dropdown
          label="Site to move agents to"
          outlined
          v-model="site"
          :options="siteOptions"
          mapOptions
          :rules="[
            (val) =>
              !!val || 'Select the site that the agents should be moved to',
          ]"
          hint="The client you are deleting has agents assigned to it. Select a Site below to move the agents to."
          filterable
        />
      </CardFooter>
      <Separator />
      <CardFooter class="px-4 py-4 justify-end">
        <UiButton variant="ghost" type="button" @click="onDialogHide">
          Cancel
        </UiButton>
        <UiButton
          variant="destructive"
          type="submit"
          :loading="loading"
          :disabled="siteOptions.length === 0"
        >
          <Loader2 v-if="loading" class="h-4 w-4 animate-spin" />
          <span>Move</span>
        </UiButton>
      </CardFooter>
    </form>
  </Card>
</template>

<script>
// composition imports
import { ref, onMounted } from "vue";
import { useQuasar } from "quasar";
import { Trash2, X, Loader2 } from "lucide-vue-next";
import { openDialog, useDialogComponent } from "@/composables/dialog";
import { notifySuccess } from "@/utils/notify";
import { fetchClients, removeClient, removeSite } from "@/api/clients";
import { formatSiteOptions } from "@/utils/format";

// ui imports
import UiButton from "@/components/ui/Button.vue";
import AreYouSureDialog from "@/components/ui/AreYouSureDialog.vue";
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Separator from "@/components/ui/Separator.vue";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";

export default {
  name: "DeleteClient",
  emits: ["ok", "hide"],
  components: {



    CardHeader, CardFooter,


    Card,

    Separator,
    TacticalDropdown,
    AreYouSureDialog,
    UiButton,
    Trash2,
    X,
    Loader2,
  },
  props: {
    object: !Object,
    type: !String,
  },
  setup(props) {
    // setup dialog
    const $q = useQuasar();
    const { onDialogOK, onDialogHide } = useDialogComponent();

    // delete client logic
    const loading = ref(false);
    const site = ref(null);
    const siteOptions = ref([]);

    function submit() {
      openDialog(AreYouSureDialog, {
        componentProps: {
          title: "Are you sure?",
          message: `Deleting ${props.type} ${props.object.name}. ${props.object.agent_count} agents will be moved to the selected site`,
          okLabel: "Delete",
        },
      }).onOk(async () => {
        loading.value = true;
        try {
          const result =
            props.type === "client"
              ? await removeClient(props.object.id, {
                  move_to_site: site.value,
                })
              : await removeSite(props.object.id, { move_to_site: site.value });
          notifySuccess(result);
          onDialogOK();
        } catch (e) {
          console.error(e);
        }
        loading.value = false;
      });
    }

    async function getSiteOptions() {
      $q.loading.show();
      const clients = await fetchClients();
      $q.loading.hide();

      if (props.type === "client") {
        // filter out client that is being deleted
        siteOptions.value = Object.freeze(
          formatSiteOptions(
            clients.filter((client) => client.id !== props.object.id)
          )
        );
      } else {
        // filter out site that is being dleted
        clients.forEach(
          (client) =>
            (client.sites = client.sites.filter(
              (site) => site.id !== props.object.id
            ))
        );
        siteOptions.value = Object.freeze(formatSiteOptions(clients));
      }
    }

    onMounted(getSiteOptions);

    return {
      site,
      loading,
      siteOptions,

      // methods
      submit,

      // dialog plugin
      onDialogHide,
      onDialogOK,
    };
  },
};
</script>
