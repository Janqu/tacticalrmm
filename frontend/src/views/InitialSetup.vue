<template>
  <div class="q-pa-md">
    <div class="row">
      <div class="col"></div>
      <div class="col">
        <Card>
          <CardFooter class="justify-center">
            <a href="https://docs.tacticalrmm.com/guide_gettingstarted/" target="_blank"><UiButton variant="secondary" class="full-width">Getting Started</UiButton></a>
          </CardFooter>
          <CardHeader class="row items-center">
            <div class="text-h5 text-weight-bold">Initial Setup</div>
          </CardHeader>
          <q-form @submit.prevent="finish">
            <CardContent>
              <div>Add Client:</div>
              <q-input
                dense
                outlined
                v-model="client.name"
                :rules="[(val) => !!val || '*Required']"
              >
                <template v-slot:prepend>
                  <Building2 />
                </template>
              </q-input>
            </CardContent>
            <CardContent>
              <div>Add Site:</div>
              <q-input
                dense
                outlined
                v-model="site.name"
                :rules="[(val) => !!val || '*Required']"
              >
                <template v-slot:prepend>
                  <Building />
                </template>
              </q-input>
            </CardContent>
            <CardContent>
              <div>Default timezone for agents:</div>
              <tactical-dropdown
                filterable
                dense
                options-dense
                outlined
                v-model="timezone"
                :options="allTimezones"
              />
            </CardContent>

            <CardFooter>
              <div>
                Company name:
                <Tooltip>
                  <template #trigger>
                  <Info class="h-4 w-4 q-ml-sm cursor-pointer" />
                  </template>
                </Tooltip>
              </div>

              <q-input dense outlined v-model="companyname"> </q-input>
            </CardFooter>

            <CardFooter class="justify-center">
              <UiButton variant="default" class="full-width" type="submit">Finish</UiButton>
            </CardFooter>
          </q-form>
        </Card>
      </div>
      <div class="col"></div>
    </div>
  </div>
</template>

<script>
import mixins from "@/mixins/mixins";
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import { Building2, Building, Info } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

export default {
  name: "InitialSetup",
  components: {





 UiButton,




 Info,



 Building,


 Building2,

 CardHeader, CardContent, CardFooter,
 Card, TacticalDropdown ,
    Tooltip,},
  mixins: [mixins],
  data() {
    return {
      client: {
        name: "",
      },
      site: {
        name: "",
      },
      allTimezones: [],
      timezone: null,
      arch: "64",
      companyname: "",
    };
  },
  methods: {
    finish() {
      this.$q.loading.show();
      const data = {
        client: this.client,
        site: this.site,
        timezone: this.timezone,
        companyname: this.companyname,
        initialsetup: true,
      };
      this.$axios
        .post("/clients/", data)
        .then(() => {
          this.$q.loading.hide();
          this.$router.push({ name: "Dashboard" });
        })
        .catch(() => this.$q.loading.hide());
    },
    getSettings() {
      this.$axios.get("/core/settings/").then((r) => {
        this.allTimezones = Object.freeze(r.data.all_timezones);
        this.timezone = r.data.default_time_zone;
      });
    },
  },
  mounted() {
    this.getSettings();
  },
};
</script>
