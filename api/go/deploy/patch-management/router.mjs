import { createRouter, createWebHistory } from "vue-router";
import { useAuthStore } from "@/stores/auth";
import PatchManagement from "./PatchPage.vue";

export function guardPatchRoute(to, from, auth, location) {
  if (to.name === "PatchManagement") {
    if (auth.loggedIn) return true;
    auth.next = to.fullPath;
    location.replace("/login");
  } else {
    if (to.path === "/expired") auth.next = from.fullPath;
    location.assign(to.fullPath);
  }
  return false;
}

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: "/patch-management/:agent_id", name: "PatchManagement", component: PatchManagement },
    { path: "/", name: "Dashboard", component: { render: () => null } },
    { path: "/:pathMatch(.*)*", component: { render: () => null } },
  ],
});

router.beforeEach((to, from) => guardPatchRoute(to, from, useAuthStore(), window.location));
