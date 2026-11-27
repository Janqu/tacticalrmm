import { createRouter, createWebHistory } from "vue-router";
import { useAuthStore } from "@/stores/auth";
import RemoteBackground from "@/views/RemoteBackground.vue";

export function guardRemoteRoute(to, from, auth, location) {
  if (to.name === "RemoteBackground") {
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
    { path: "/remotebackground/:agent_id", name: "RemoteBackground", component: RemoteBackground },
    { path: "/", name: "Dashboard", component: { render: () => null } },
    { path: "/:pathMatch(.*)*", component: { render: () => null } },
  ],
});

router.beforeEach((to, from) => guardRemoteRoute(to, from, useAuthStore(), window.location));
