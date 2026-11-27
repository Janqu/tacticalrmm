// Remote Background has its own window; keep its release independent of the dashboard.
import { createApp } from "vue";
import App from "@/App.vue";
import "@fontsource-variable/inter/index.css";
import "@fontsource-variable/jetbrains-mono/index.css";
import "@/css/app.css";
import "@/css/app.sass";
import { router } from "./router.mjs";
import piniaBoot from "@/boot/pinia";
import axiosBoot from "@/boot/axios";
import errorLoggingBoot from "@/boot/error-logging";

const app = createApp(App);
piniaBoot({ app });
app.use(router);
axiosBoot({ app, router });
errorLoggingBoot({ app });
await router.isReady();
app.mount("#q-app");
