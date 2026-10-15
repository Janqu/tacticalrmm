<template>
  <router-view />
  <Toaster />
  <!-- Dialogs opened with openDialog() live here, one host each so every
       dialog can provide its own id to the component it mounts. -->
  <DialogHost v-for="dialog in dialogs" :key="dialog.id" :dialog="dialog" />
</template>

<script>
import Toaster from "@/components/ui/Toaster.vue";
import DialogHost from "@/components/ui/DialogHost.vue";
import { openDialogs } from "@/composables/dialog";

export default {
  name: "App",
  components: { Toaster, DialogHost },
  setup() {
    return { dialogs: openDialogs() };
  },
};
</script>

<style lang="sass">
body
  overflow-y: hidden

a
  color: $primary

.tbl-sticky
  thead tr th
    position: sticky
    z-index: 1
  thead tr:first-child th
    top: 0

.tabs-tbl-sticky

  thead tr th
    position: sticky
    z-index: 1
  thead tr:first-child th
    top: 0

.remote-bg-tbl-sticky
  max-height: 70vh

  thead tr th
    position: sticky
    z-index: 1
  thead tr:first-child th
    top: 0

.audit-mgr-tbl-sticky
  max-height: 75vh

  thead tr th
    position: sticky
    z-index: 1
  thead tr:first-child th
    top: 0

.settings-tbl-sticky
  max-height: 60vh

  thead tr th
    position: sticky
    z-index: 1
  thead tr:first-child th
    top: 0

.agents-tbl-sticky
  thead tr th
    position: sticky
    z-index: 1
  thead tr:first-child th
    top: 0

.table-bgcolor
  .q-table__top,
  .q-table__bottom,
  thead tr:first-child th
    background-color: $qdt-surface-3-light

.table-bgcolor-dark
  .q-table__top,
  .q-table__bottom,
  thead tr:first-child th
    background-color: $qdt-surface-3-dark

.bg-dark
  background-color: --q-page-dark

.bg-light
  background-color: #ffffff

.highlight
  background-color: rgba($qdt-peach, 0.28)

.highlight-dark
  background-color: rgba($qdt-peach, 0.18)

.action-completed
  background-color: $positive

.agent-offline
  background: rgba($qdt-status-offline, 0.18) !important

.agent-overdue
  background: rgba($qdt-status-overdue, 0.18) !important

.min-width
  min-width: 0px !important
</style>
