<template>
  <Card style="min-width: 85vh">
    <CardHeader class="row items-center">
      <div class="text-h6">Code Signing</div>
      <q-space />
      <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
    </CardHeader>
    <CardContent class="row">
      <Tooltip>
        <template #trigger>
        <UiButton variant="default" :disable="!settings.token" class="full-width" @click="doCodeSign" :loading="loading"><template v-slot:loading>
            <q-spinner-facebook />
          </template></UiButton>
        </template>
          Force all existing agents to be updated to the code-signed
                    version
      </Tooltip>
    </CardContent>
    <q-form @submit.prevent="editToken">
      <CardContent class="row">
        <div class="col-2">Token:</div>
        <div class="col-1"></div>
        <q-input
          outlined
          dense
          v-model="settings.token"
          class="col-9 q-pa-none"
          :rules="[(val) => !!val || 'Token is required']"
        />
      </CardContent>
      <CardFooter class="row items-center">
        <UiButton variant="default" type="submit">Save</UiButton>
        <q-space />
        <UiButton variant="destructive" @click="confirmDelete">Delete</UiButton>
      </CardFooter>
    </q-form>
  </Card>
</template>

<script>
import { ref, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useQuasar } from "quasar";
import axios from "axios";
import { notifySuccess } from "@/utils/notify";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

const endpoint = "/core/codesign/";

export default {
  components: {


 UiButton,

 CardHeader, CardContent, CardFooter,
 Card, Tooltip },
  name: "CodeSign",
  setup() {
    const $q = useQuasar();
    const settings = ref({ token: "" });
    const loading = ref(false);

    async function getToken() {
      try {
        const { data } = await axios.get(endpoint);
        settings.value = data;
      } catch (e) {
        console.error(e);
      }
    }

    async function deleteToken() {
      try {
        await axios.delete(endpoint);
        notifySuccess("Token was deleted!");
        await getToken();
      } catch (e) {
        console.error(e);
      }
    }

    function confirmDelete() {
      $q.dialog({
        title: "Delete token?",
        cancel: true,
        persistent: true,
      }).onOk(() => {
        deleteToken();
      });
    }

    async function doCodeSign() {
      loading.value = true;
      try {
        const { data } = await axios.post(endpoint);
        loading.value = false;
        notifySuccess(data);
      } catch (e) {
        loading.value = false;
        console.error(e);
      }
    }

    async function editToken() {
      $q.loading.show();
      try {
        const { data } = await axios.patch(endpoint, settings.value);
        $q.loading.hide();
        notifySuccess(data);
      } catch (e) {
        $q.loading.hide();
        console.error(e);
      }
    }

    onMounted(() => {
      getToken();
    });

    return {
      settings,
      loading,
      confirmDelete,
      doCodeSign,
      editToken,
    };
  },
};
</script>
