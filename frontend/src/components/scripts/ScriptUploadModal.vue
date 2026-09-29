<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="width: 40vw">
      <q-bar>
        Add Script
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <q-form id="scriptUploadForm" @submit="submitForm">
        <CardHeader>
          <q-input
            label="Name"
            outlined
            dense
            v-model="script.name"
            :rules="[(val) => !!val || '*Required']"
          />
        </CardHeader>

        <CardContent>
          <q-input
            label="Description"
            outlined
            dense
            v-model="script.description"
          />
        </CardContent>

        <CardContent>
          <tactical-dropdown
            v-model="script.category"
            :options="categories"
            label="Category"
            hint="Press Enter or Tab when adding a new value"
            outlined
            filterable
            clearable
            new-value-mode="add-unique"
          />
        </CardContent>

        <CardContent>
          <q-file label="Script Upload" v-model="file" filled dense counter>
            <template v-slot:prepend>
              <Paperclip />
            </template>
          </q-file>
        </CardContent>

        <CardContent>
          <tactical-dropdown
            v-model="script.shell"
            :options="shellOptions"
            label="Type"
            outlined
            mapOptions
          />
        </CardContent>

        <CardContent>
          <tactical-dropdown
            v-model="script.supported_platforms"
            :options="agentPlatformOptions"
            label="Supported Platforms (All supported if blank)"
            clearable
            mapOptions
            filled
            multiple
          />
        </CardContent>

        <CardContent>
          <tactical-dropdown
            v-model="script.args"
            label="Script Arguments"
            placeholder="(press Enter after typing each argument)"
            filled
            use-input
            multiple
            hide-dropdown-icon
            input-debounce="0"
            new-value-mode="add"
          />
        </CardContent>

        <CardContent>
          <tactical-dropdown
            v-model="script.env_vars"
            label="Environment Variables"
            placeholder="(press Enter after typing each key=value pair)"
            filled
            use-input
            multiple
            hide-dropdown-icon
            input-debounce="0"
            new-value-mode="add"
          />
        </CardContent>

        <CardFooter>
          <q-input
            label="Default Timeout"
            type="number"
            outlined
            dense
            v-model.number="script.default_timeout"
            :rules="[(val) => val >= 5 || 'Minimum is 5']"
          />
        </CardFooter>

        <CardFooter>
          <q-space />
          <UiButton variant="ghost" v-close-popup>Cancel</UiButton>
          <UiButton variant="ghost" :loading="loading" type="submit">Add</UiButton>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { ref, watch } from "vue";
import { useDialogPluginComponent } from "quasar";
import { saveScript } from "@/api/scripts";
import { agentPlatformOptions } from "@/composables/agents";
import { notifySuccess } from "@/utils/notify";

// ui imports
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Tooltip from "@/components/ui/Tooltip.vue";

// static data
import { shellOptions } from "@/composables/scripts";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import { Paperclip } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;
export default {
  components: {



 UiButton,


 Paperclip,

 CardHeader, CardContent, CardFooter,
 Card, TacticalDropdown ,
    Tooltip,},
  name: "ScriptModal",
  emits: [...useDialogPluginComponent.emits],
  props: {
    categories: !Array,
  },
  setup() {
    // setup quasar plugins
    const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

    // script upload logic
    const script = ref({});
    const file = ref(null);
    const loading = ref(false);

    watch(file, (newValue) => {
      if (newValue) {
        // base64 encode the script and delete file
        const reader = new FileReader();
        reader.onloadend = () => {
          script.value.script_body = reader.result;
        };

        reader.readAsText(file.value);
      } else {
        script.value.script_body = "";
      }
    });

    async function submitForm() {
      loading.value = true;
      let result = "";
      try {
        result = await saveScript(script.value);
        onDialogOK();
        notifySuccess(result);
      } catch (e) {
        console.error(e);
      }

      loading.value = false;
    }

    return {
      // reactive data
      script,
      file,
      loading,

      // non-reactive data
      shellOptions,
      agentPlatformOptions,

      // methods
      submitForm,

      // quasar dialog
      dialogRef,
      onDialogHide,
    };
  },
};
</script>
