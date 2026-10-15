<template>
  <q-dialog
    ref="dialogRef"
    maximized
    @hide="
      closeQR();
      closeDetails();
      closeSetup();
      onDialogHide();
    "
  >
    <Card class="mdm-surface q-dialog-plugin flex flex-col">
      <header class="flex flex-wrap items-center gap-3 border-b px-5 py-3">
        <Smartphone class="h-5 w-5 text-brand" />
        <h1 class="text-lg font-semibold">Mobile Geräte</h1>
        <span class="text-sm text-muted-foreground"
          >Android · iOS · iPadOS</span
        >
        <div class="flex-1" />
        <Button variant="ghost" :disabled="loading" @click="load">
          <RefreshCw class="h-4 w-4" /> Aktualisieren
        </Button>
        <Button
          variant="ghost"
          size="icon"
          aria-label="Schließen"
          @click="onDialogCancel"
        >
          <X class="h-4 w-4" />
        </Button>
      </header>

      <main
        class="mx-auto w-full max-w-7xl flex-1 overflow-auto p-5"
        :aria-busy="loading"
      >
        <div
          v-if="error"
          class="mb-4 rounded border border-destructive/50 p-3 text-destructive"
          role="alert"
        >
          {{ error }}
        </div>
        <template v-if="options">
          <div class="mb-5 grid gap-3 md:grid-cols-2">
            <section class="mdm-platform rounded-lg border bg-muted/30 p-4">
              <h2 class="font-semibold">Android einrichten</h2>
              <p class="mt-1 text-sm">Google-Zugang hinterlegen, Kunden verbinden, dann das erste Gerät per QR-Code registrieren.</p>
              <p class="mdm-status mt-2 text-sm" role="status">{{ options.android_configured ? "Google-Zugang hinterlegt" : "Google-Zugang fehlt noch" }} · {{ options.android_connections?.length || 0 }} Kunden verbunden</p>
              <p v-if="!options.can_configure_android" class="mt-2 text-sm text-muted-foreground">Ein Administrator übernimmt die Einrichtung. Danach kannst du Geräte mit den passenden Rechten registrieren.</p>
            </section>
            <section class="mdm-platform rounded-lg border bg-muted/30 p-4">
              <h2 class="font-semibold">iPhone und iPad</h2>
              <p class="mt-1 text-sm">Geräte können bereits einem Kunden zugeordnet und im Bestand erfasst werden.</p>
              <p class="mt-2 text-sm text-muted-foreground">Die Apple-Anbindung ist noch nicht verfügbar. Dafür sind hier noch keine Zertifikate nötig.</p>
            </section>
          </div>
          <div class="mdm-toolbar mb-4 flex flex-wrap items-center gap-3">
            <q-select
              v-model="client"
              :options="clients"
              emit-value
              map-options
              clearable
              outlined
              dense
              label="Kunde"
              class="min-w-60"
              @update:model-value="changeClient"
            />
            <q-select
              v-model="site"
              :options="sites"
              emit-value
              map-options
              clearable
              outlined
              dense
              label="Standort"
              class="min-w-60"
              @update:model-value="changeScope"
            />
            <div class="flex-1" />
            <Button
              v-if="
                options.can_manage &&
                options.can_configure_android
              "
              variant="outline"
              :disabled="loading || busy"
              @click="openConnection"
              >Android einrichten</Button
            >
            <Button
              v-if="options.can_manage"
              :disabled="loading || !options.sites.length"
              @click="edit()"
            >
              <Plus class="h-4 w-4" /> Gerät vormerken
            </Button>
          </div>
          <p v-if="!options.sites.length" class="mb-4 text-sm" role="status">
            Es sind keine freigegebenen Standorte vorhanden. Zuerst einen Kunden
            und Standort anlegen oder die Rollenfreigabe prüfen.
          </p>
          <p
            v-if="client && options.android_configured"
            class="mb-4 text-sm"
            role="status"
          >
            {{
              connectionFor({ client_id: client })
                ? `Android-Richtlinie: ${connectionFor({ client_id: client }).policy_name}`
                : "Für diesen Kunden fehlt die Android-Verbindung. Ein Administrator kann sie einrichten."
            }}
          </p>

          <q-tabs v-model="tab" align="left" no-caps class="mb-4 border-b">
            <q-tab name="devices" label="Gerätebestand" />
            <q-tab name="events" label="Änderungsprotokoll" />
          </q-tabs>
          <q-table
            v-if="tab === 'devices'"
            flat
            bordered
            :rows="devices"
            :columns="columns"
            row-key="id"
            :loading="loading"
            hide-pagination
            :pagination="{ rowsPerPage: 0 }"
            no-data-label="Keine Geräte vorgemerkt."
          >
            <template #no-data>
              <div class="mdm-empty" role="status">
                <Smartphone class="h-6 w-6" aria-hidden="true" />
                <strong>{{ client || site ? "Keine Geräte für diese Auswahl" : "Noch keine mobilen Geräte" }}</strong>
                <p>{{ client || site ? "Ändere die Filter oder merke ein Gerät für diesen Standort vor." : "Mit „Gerät vormerken“ legst du den ersten Eintrag an. Für die QR-Registrierung zuerst Android einrichten." }}</p>
              </div>
            </template>
            <template #body-cell-name="props">
              <q-td :props="props">
                <Button
                  variant="link"
                  :disabled="loading"
                  @click="openDetails(props.row)"
                  >{{ props.row.name }}</Button
                >
              </q-td>
            </template>
            <template #body-cell-platform="props">
              <q-td :props="props">{{
                platformNames[props.row.platform]
              }}</q-td>
            </template>
            <template #body-cell-state="props">
              <q-td :props="props"
                ><q-badge outline color="grey-7">{{
                  stateNames[props.row.state] || props.row.state
                }}</q-badge>
                <div v-if="props.row.state !== 'planned'" class="mt-1 text-xs">
                  Google: {{ props.row.provider_state || "–" }} / angewendet:
                  {{ props.row.applied_state || "–" }}<br />
                  Letzte Gerätemeldung: {{ dateLabel(props.row.last_seen)
                  }}<br />
                  Abgeglichen: {{ dateLabel(props.row.synced_at) }}<br />
                  <template v-if="props.row.enrollment_revoked_at">
                    Code widerrufen:
                    {{ dateLabel(props.row.enrollment_revoked_at) }}<br />
                  </template>
                  <template
                    v-else-if="props.row.enrollment_revoke_requested_at"
                  >
                    Codewiderruf noch unbestätigt – erneut prüfen<br />
                  </template>
                  <template v-else-if="props.row.state === 'enrolling'">
                    Codeablauf: {{ dateLabel(props.row.enrollment_expires_at)
                    }}<br />
                  </template>
                  Richtlinie erfüllt:
                  {{
                    props.row.policy_compliant == null
                      ? "Unbekannt"
                      : props.row.policy_compliant
                        ? "Ja"
                        : "Nein"
                  }}
                  <q-tooltip
                    >Vorgabe: {{ props.row.android_policy || "–" }} ·
                    Angewendet: {{ props.row.applied_policy || "–" }}</q-tooltip
                  >
                </div></q-td
              >
            </template>
            <template #body-cell-actions="props">
              <q-td :props="props">
                <div
                  v-if="options.can_manage"
                  class="flex flex-wrap justify-end gap-1"
                >
                  <template
                    v-if="
                      props.row.platform === 'android' &&
                      options.android_configured
                    "
                  >
                    <Button
                      v-if="
                        props.row.state !== 'managed' &&
                        !props.row.enrollment_revoke_requested_at &&
                        connectionFor(props.row)
                      "
                      size="sm"
                      variant="outline"
                      :disabled="loading || busy"
                      @click="enroll(props.row)"
                    >
                      {{
                        props.row.state === "planned"
                          ? "Registrieren"
                          : "Code anzeigen"
                      }}
                    </Button>
                    <Button
                      v-if="props.row.state !== 'planned'"
                      size="sm"
                      variant="outline"
                      :disabled="loading || busy"
                      @click="sync(props.row)"
                      >Status abgleichen</Button
                    >
                    <Button
                      v-if="
                        !props.row.enrollment_revoked_at &&
                        (props.row.state === 'enrolling' ||
                          props.row.enrollment_revoke_requested_at)
                      "
                      size="sm"
                      variant="outline"
                      :disabled="loading || busy"
                      @click="revoke(props.row)"
                      >{{
                        props.row.enrollment_revoke_requested_at
                          ? "Widerruf erneut prüfen"
                          : "Code widerrufen"
                      }}</Button
                    >
                  </template>
                  <Button
                    size="sm"
                    variant="ghost"
                    :disabled="loading"
                    v-if="props.row.state === 'planned'"
                    @click="edit(props.row)"
                    >Bearbeiten</Button
                  >
                  <Button
                    size="sm"
                    variant="ghost"
                    :disabled="loading"
                    v-if="props.row.state === 'planned'"
                    @click="remove(props.row)"
                    >Vormerkung entfernen</Button
                  >
                </div>
              </q-td>
            </template>
          </q-table>
          <q-table
            v-else
            flat
            bordered
            :rows="events"
            :columns="eventColumns"
            row-key="id"
            :loading="loading"
            hide-pagination
            :pagination="{ rowsPerPage: 0 }"
            no-data-label="Keine Änderungen vorhanden."
          >
            <template #body-cell-changes="props">
              <q-td :props="props">
                <div
                  v-for="change in changes(props.row)"
                  :key="change"
                  class="whitespace-normal"
                >
                  {{ change }}
                </div>
              </q-td>
            </template>
          </q-table>
          <div class="mt-4 flex items-center justify-between gap-3">
            <span class="text-sm text-muted-foreground" role="status"
              >{{ tab === "devices" ? deviceCount : eventCount }} Einträge</span
            >
            <q-pagination
              v-if="tab === 'devices'"
              v-model="devicePage"
              :max="Math.max(1, Math.ceil(deviceCount / 50))"
              :max-pages="5"
              :disable="loading"
              direction-links
              @update:model-value="load"
            />
            <q-pagination
              v-else
              v-model="eventPage"
              :max="Math.max(1, Math.ceil(eventCount / 50))"
              :max-pages="5"
              :disable="loading"
              direction-links
              @update:model-value="load"
            />
          </div>
        </template>
        <q-spinner
          v-else-if="loading"
          color="primary"
          size="32px"
          aria-label="Lädt"
        />
      </main>
    </Card>
  </q-dialog>

  <q-dialog v-model="detailOpen" @hide="closeDetails">
    <Card class="mdm-surface w-full" style="width: 1000px; max-width: 95vw">
      <header class="flex items-center gap-3 border-b px-5 py-3">
        <h2 class="text-lg font-semibold">
          {{ detail?.name || "Gerätedetails" }}
        </h2>
        <div class="flex-1" />
        <Button variant="outline" :disabled="detailLoading" @click="loadDetails"
          >Daten neu laden</Button
        >
        <Button
          variant="ghost"
          size="icon"
          aria-label="Gerätedetails schließen"
          @click="closeDetails"
          ><X class="h-4 w-4"
        /></Button>
      </header>
      <CardContent class="space-y-5" :aria-busy="detailLoading">
        <p v-if="detailError" role="alert" class="text-destructive">
          {{ detailError }}
        </p>
        <q-spinner
          v-if="detailLoading"
          aria-label="Gerätedetails werden geladen"
        />
        <template v-if="detail">
          <p role="status" class="rounded border bg-muted/30 p-3 text-sm">
            {{ detailHint(detail) }}
          </p>
          <p class="text-sm text-muted-foreground">
            Gespeicherter Stand, kein Live-Status. „Daten neu laden“ liest den
            Bestand; der Google-Abgleich erfolgt über „Status abgleichen“ in der
            Geräteliste.
          </p>
          <div class="grid gap-5 md:grid-cols-2">
            <section v-for="section in detailSections" :key="section.title">
              <h3 class="mb-2 font-semibold">{{ section.title }}</h3>
              <dl class="grid grid-cols-2 gap-x-4 gap-y-2 text-sm">
                <template v-for="[label, value] in section.fields" :key="label">
                  <dt class="text-muted-foreground">{{ label }}</dt>
                  <dd class="break-words">
                    {{
                      value === null || value === undefined || value === ""
                        ? "–"
                        : value
                    }}
                  </dd>
                </template>
              </dl>
            </section>
          </div>
          <h3 class="font-semibold">Verlauf dieses Geräts</h3>
          <q-table
            flat
            bordered
            :rows="detailEvents"
            :columns="eventColumns.filter((column) => column.name !== 'device')"
            row-key="id"
            :loading="detailLoading"
            hide-pagination
            :pagination="{ rowsPerPage: 0 }"
            no-data-label="Keine Änderungen vorhanden."
          >
            <template #body-cell-changes="props">
              <q-td :props="props"
                ><div
                  v-for="change in changes(props.row)"
                  :key="change"
                  class="whitespace-normal"
                >
                  {{ change }}
                </div></q-td
              >
            </template>
          </q-table>
        </template>
        <div v-if="detailCount" class="flex items-center justify-between gap-3">
          <span class="text-sm">{{ detailCount }} Protokolleinträge</span>
          <q-pagination
            v-model="detailPage"
            :max="Math.max(1, Math.ceil(detailCount / 50))"
            :max-pages="5"
            :disable="detailLoading"
            direction-links
            @update:model-value="loadDetails"
          />
        </div>
      </CardContent>
    </Card>
  </q-dialog>
  <q-dialog v-model="formOpen" persistent>
    <Card class="mdm-surface w-full max-w-xl">
      <q-form @submit="save">
        <CardContent class="space-y-4">
          <h2 class="text-lg font-semibold">
            {{ editingID ? "Vormerkung bearbeiten" : "Gerät vormerken" }}
          </h2>
          <q-select
            v-model="form.site_id"
            :options="formSites"
            emit-value
            map-options
            outlined
            dense
            label="Kunde / Standort"
            :disable="!!editingID || saving"
            :rules="[required]"
          />
          <q-select
            v-model="form.platform"
            :options="platformOptions"
            emit-value
            map-options
            outlined
            dense
            label="Plattform"
            :disable="saving"
            :rules="[required]"
          />
          <q-input
            v-model.trim="form.name"
            label="Gerätebezeichnung"
            outlined
            dense
            maxlength="255"
            :disable="saving"
            :rules="[required]"
          />
          <q-input
            v-model.trim="form.serial_number"
            label="Seriennummer (optional)"
            outlined
            dense
            maxlength="255"
            :disable="saving"
          />
          <q-input
            v-model.trim="form.model_name"
            label="Modell (optional)"
            outlined
            dense
            maxlength="255"
            :disable="saving"
          />
          <q-input
            v-model.trim="form.assigned_to"
            label="Zugewiesen an (optional)"
            outlined
            dense
            maxlength="255"
            :disable="saving"
          />
          <p v-if="formError" class="text-sm text-destructive" role="alert">
            {{ formError }}
          </p>
        </CardContent>
        <CardFooter class="justify-end gap-2">
          <Button variant="ghost" :disabled="saving" @click="formOpen = false"
            >Abbrechen</Button
          >
          <Button type="submit" :disabled="saving">{{
            saving ? "Speichert …" : "Speichern"
          }}</Button>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
  <q-dialog v-model="connectionOpen" persistent @hide="closeSetup">
    <Card class="mdm-surface mdm-setup w-full">
      <header class="mdm-setup-heading">
        <h2>Android einrichten</h2>
        <p>Google-Zugang hinterlegen, Kunden verbinden und das erste Gerät registrieren.</p>
      </header>
      <CardContent class="mdm-setup-content" :aria-busy="setupLoading || busy">
        <p v-if="setupLoading" class="mdm-loading" role="status"><q-spinner aria-hidden="true" /> Einrichtung wird geladen …</p>
        <p v-if="connectionError" role="alert" class="mdm-setup-error text-destructive">{{ connectionError }}</p>
        <q-stepper v-if="setupStatus" v-model="setupStep" class="mdm-steps" flat color="primary" alternative-labels>
          <q-step :name="1" title="Google-Zugang" icon="cloud" :done="setupStatus.configured">
            <div class="space-y-4">
              <p v-if="setupStatus.configured" role="status">Google-Zugang für Projekt <strong>{{ setupStatus.project_id }}</strong> ist hinterlegt.</p>
              <template v-else-if="setupStatus.can_upload">
                <p>Wähle einmalig die JSON-Schlüsseldatei deines Google-Servicekontos. Der Zugang wird geprüft und geschützt auf dem Server gespeichert.</p>
                <p class="text-sm text-muted-foreground">Das Google-Projekt muss für Android Management vorbereitet und freigegeben sein. Die Datei allein erstellt noch kein Google-Unternehmen und keine Richtlinie.</p>
                <a class="mdm-help-link text-primary underline" href="https://developers.google.com/android/management/service-account" target="_blank" rel="noopener noreferrer">Google-Zugang vorbereiten ↗</a>
                <q-file v-model="credentialFile" outlined label="Google-JSON-Datei auswählen" accept=".json,application/json" :max-file-size="65536" :disable="busy" @rejected="connectionError = 'Bitte eine JSON-Datei mit höchstens 64 KB auswählen.'" />
                <Button :disabled="busy || !credentialFile" @click="uploadGoogleAccess">{{ busy ? "Prüft Google-Zugang …" : "Prüfen und speichern" }}</Button>
              </template>
              <p v-else role="status">Die Einrichtung per Datei-Upload ist auf diesem Server noch nicht freigeschaltet. Bitte den Serveradministrator um Aktivierung der MDM-Einstellungen bitten.</p>
              <Button v-if="setupStatus.configured" :disabled="setupLoading || busy" @click="loadAndroidEnterprises">Weiter: Kunde verbinden</Button>
            </div>
          </q-step>
          <q-step :name="2" title="Kunde verbinden" icon="business" :done="!!setupConnection">
            <q-form class="space-y-4" @submit="connectAndroid">
              <p>Wähle den Kunden und sein bestehendes Google-Unternehmen. Die verfügbaren Richtlinien werden automatisch geladen.</p>
              <q-select v-model="connectionForm.client_id" :options="clients" emit-value map-options outlined label="Kunde" :disable="busy || setupLoading" :rules="[required]" @update:model-value="resetSetupCustomer" />
              <p v-if="!clients.length" role="status">Bitte zuerst einen Kunden mit Standort anlegen.</p>
              <p v-if="setupConnection" role="status">Dieser Kunde ist bereits verbunden: {{ setupConnection.enterprise_name }} · {{ setupConnection.policy_name }}.</p>
              <template v-else>
                <q-select v-model="connectionForm.enterprise_name" :options="enterpriseChoices" option-value="name" option-label="label" emit-value map-options outlined label="Google-Unternehmen" :disable="busy || setupLoading || !connectionForm.client_id" :rules="[required]" @update:model-value="loadAndroidPolicies" />
                <p v-if="!setupLoading && !enterpriseChoices.length" role="status" class="text-sm">Noch kein Google-Unternehmen gefunden. Es muss zuerst im freigegebenen Google-Projekt eingerichtet werden. Danach die Liste neu laden.</p>
                <q-select v-model="connectionForm.policy_name" :options="policyChoices" option-value="name" option-label="label" emit-value map-options outlined label="Geräterichtlinie" :disable="busy || setupLoading || !connectionForm.enterprise_name" :rules="[required]" />
                <p v-if="connectionForm.enterprise_name && !setupLoading && !policyChoices.length" role="status" class="text-sm">Für dieses Google-Unternehmen wurde keine Richtlinie gefunden. Bitte zuerst eine Richtlinie bei Google anlegen.</p>
                <p class="text-sm text-muted-foreground">Die Zuordnung ist fest: Dieses Google-Unternehmen wird genau diesem Kunden zugeordnet. Die gewählte Richtlinie gilt bei neuen Registrierungen.</p>
                <Button type="submit" :disabled="busy || setupLoading || !connectionForm.client_id || !connectionForm.enterprise_name || !connectionForm.policy_name">{{ busy ? "Prüft Verbindung …" : "Kunde verbinden" }}</Button>
              </template>
              <Button v-if="setupConnection" type="button" :disabled="busy" @click="setupStep = 3">Weiter: Erstes Gerät</Button>
              <Button type="button" variant="ghost" :disabled="busy || setupLoading" @click="loadAndroidEnterprises">Google-Liste neu laden</Button>
              <Button type="button" variant="ghost" :disabled="busy || setupLoading" @click="setupStep = 1">Zurück</Button>
            </q-form>
          </q-step>
          <q-step :name="3" title="Erstes Gerät" icon="smartphone">
            <div class="space-y-4">
              <p role="status">Der Kunde ist verbunden. Jetzt kannst du ein Android-Firmengerät erfassen.</p>
              <ol class="list-decimal space-y-2 pl-5">
                <li>Gerät mit dem richtigen Kundenstandort vormerken.</li>
                <li>Beim Gerät „Registrieren“ wählen und den QR-Code öffnen.</li>
                <li>Auf einem neuen oder bereits zurückgesetzten Android-Gerät im Begrüßungsbildschirm sechsmal dieselbe Stelle antippen und den QR-Code scannen.</li>
              </ol>
              <p class="text-sm text-muted-foreground">Der Code gilt eine Stunde für ein Gerät. Dieser Assistent setzt kein Gerät zurück. App-Verteilung sowie Sperr- und Löschaufträge sind noch nicht verfügbar.</p>
              <Button :disabled="!setupConnection" @click="setupFirstDevice">Gerät vormerken</Button>
              <Button variant="ghost" @click="setupStep = 2">Anderen Kunden verbinden</Button>
            </div>
          </q-step>
        </q-stepper>
      </CardContent>
      <CardFooter class="mdm-setup-footer"><Button variant="ghost" :disabled="busy" @click="closeSetup">Schließen</Button></CardFooter>
    </Card>
  </q-dialog>
  <q-dialog v-model="qrOpen" @hide="closeQR">
    <Card class="mdm-surface w-full max-w-xl">
      <CardContent class="space-y-4">
        <h2 class="text-lg font-semibold">
          Android registrieren: {{ qrDevice }}
        </h2>
        <p class="text-sm">
          Für ein neues oder bereits zurückgesetztes Firmengerät. Der Code
          erlaubt eine Registrierung und gilt höchstens eine Stunde. Beim
          Einrichten wird diese Richtlinie angewendet: {{ qrPolicy }}.
        </p>
        <p class="text-sm">
          Auf dem Android-Begrüßungsbildschirm sechsmal auf dieselbe Stelle
          tippen und den QR-Code scannen. Nur auf dem vorgesehenen Kundengerät
          verwenden; den Code vertraulich behandeln.
        </p>
        <q-spinner v-if="busy" aria-label="Registrierung wird angefragt" />
        <img
          v-if="qrImage"
          :src="qrImage"
          alt="Vertraulicher QR-Code zur Registrierung dieses Android-Firmengeräts"
          class="mx-auto max-w-full"
        />
        <p v-if="qrImage" class="text-sm">
          Gültig bis {{ dateLabel(qrExpires) }}. Danach schließen und den
          Gerätestatus abgleichen.
        </p>
        <p v-if="qrError" role="alert" class="text-sm text-destructive">
          {{ qrError }}
        </p>
      </CardContent>
      <CardFooter class="justify-end"
        ><Button variant="ghost" @click="closeQR">Schließen</Button></CardFooter
      >
    </Card>
  </q-dialog>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { useDialogPluginComponent, useQuasar } from "quasar";
import QRCode from "qrcode";
import { Plus, RefreshCw, Smartphone, X } from "lucide-vue-next";
import Button from "@/components/ui/Button.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import {
  fetchMDMAndroidSetup,
  saveMDMAndroidSetup,
  fetchMDMAndroidEnterprises,
  fetchMDMAndroidPolicies,
  connectMDMAndroid,
  enrollMDMAndroid,
  syncMDMAndroid,
  revokeMDMAndroid,
  deleteMDMDevice,
  fetchMDMDevices,
  fetchMDMEvents,
  fetchMDMOptions,
  saveMDMDevice,
} from "@/api/mdm";
import { notifySuccess } from "@/utils/notify";

defineEmits([...useDialogPluginComponent.emits]);
const { dialogRef, onDialogHide, onDialogCancel } = useDialogPluginComponent();
const $q = useQuasar();
const options = ref(null);
const loading = ref(false);
const error = ref("");
const devices = ref([]);
const events = ref([]);
const deviceCount = ref(0);
const eventCount = ref(0);
const devicePage = ref(1);
const eventPage = ref(1);
const client = ref(null);
const site = ref(null);
const tab = ref("devices");
const formOpen = ref(false);
const form = ref({});
const editingID = ref(null);
const saving = ref(false);
const formError = ref("");
const busy = ref(false);
const connectionOpen = ref(false);
const connectionForm = ref({});
const connectionError = ref("");
const setupStatus = ref(null);
const setupStep = ref(1);
const setupLoading = ref(false);
const credentialFile = ref(null);
const enterpriseChoices = ref([]);
const policyChoices = ref([]);
let setupRequest = 0;
const setupConnection = computed(() => connectionFor({ client_id: connectionForm.value.client_id }));
const qrOpen = ref(false);
const qrImage = ref("");
const qrError = ref("");
const qrDevice = ref("");
const qrPolicy = ref("");
const qrExpires = ref(null);
let qrRequest = 0;
let qrTimer;
let disposed = false;
let request = 0;
const detailOpen = ref(false);
const detailID = ref(null);
const detail = ref(null);
const detailEvents = ref([]);
const detailCount = ref(0);
const detailPage = ref(1);
const detailLoading = ref(false);
const detailError = ref("");
let detailRequest = 0;
const stateNames = {
  planned: "Vorgemerkt",
  enrolling: "Registrierung ausstehend",
  managed: "Bei Google registriert",
};
const dateLabel = (value) =>
  value ? new Date(value).toLocaleString("de-DE") : "–";
const connectionFor = (row) =>
  options.value?.android_connections?.find(
    (entry) => entry.client_id === row.client_id,
  );
const platformNames = { android: "Android", ios: "iOS", ipados: "iPadOS" };
const platformOptions = Object.entries(platformNames).map(([value, label]) => ({
  value,
  label,
}));
const required = (value) => !!value || "Pflichtfeld";
const clients = computed(() => [
  ...new Map(
    (options.value?.sites || []).map((s) => [
      s.client_id,
      { value: s.client_id, label: s.client_name },
    ]),
  ).values(),
]);
const sites = computed(() =>
  (options.value?.sites || [])
    .filter((s) => !client.value || s.client_id === client.value)
    .map((s) => ({ value: s.id, label: `${s.client_name} / ${s.name}` })),
);
const formSites = computed(() =>
  (options.value?.sites || []).map((s) => ({
    value: s.id,
    label: `${s.client_name} / ${s.name}`,
  })),
);
const columns = [
  { name: "name", label: "Gerät", field: "name", align: "left" },
  {
    name: "client",
    label: "Kunde / Standort",
    field: (row) => `${row.client_name} / ${row.site_name}`,
    align: "left",
  },
  { name: "platform", label: "Plattform", field: "platform", align: "left" },
  {
    name: "serial",
    label: "Seriennummer",
    field: (row) => row.reported_serial || row.serial_number,
    align: "left",
  },
  {
    name: "assigned",
    label: "Zugewiesen an",
    field: "assigned_to",
    align: "left",
  },
  {
    name: "model",
    label: "Modell / Android",
    field: (row) =>
      [row.reported_model || row.model_name, row.os_version]
        .filter(Boolean)
        .join(" / "),
    align: "left",
  },
  { name: "state", label: "Status", field: "state", align: "left" },
  { name: "actions", label: "Aktionen", field: "id", align: "right" },
];
const actionNames = {
  add: "Vorgemerkt",
  modify: "Bearbeitet",
  delete: "Vormerkung entfernt",
  enroll: "Registrierung begonnen",
  enroll_failed: "Registrierung abgelehnt",
  sync: "Google-Abgleich",
  revoke_requested: "Codewiderruf angefordert",
  token_revoked: "Codewiderruf bestätigt",
};
const eventColumns = [
  {
    name: "time",
    label: "Zeitpunkt",
    field: (row) => new Date(row.created_at).toLocaleString("de-DE"),
    align: "left",
  },
  { name: "actor", label: "Benutzer", field: "actor", align: "left" },
  {
    name: "device",
    label: "Gerät",
    field: (row) => row.after_value.name || row.before_value.name,
    align: "left",
  },
  {
    name: "action",
    label: "Aktion",
    field: (row) => actionNames[row.action],
    align: "left",
  },
  { name: "changes", label: "Änderungen", field: "id", align: "left" },
];
const detailSections = computed(() => {
  const row = detail.value;
  if (!row) return [];
  const sections = [
    {
      title: "Zuordnung und erfasste Angaben",
      fields: [
        ["Kunde", row.client_name],
        ["Standort", row.site_name],
        ["Plattform", platformNames[row.platform]],
        ["Zugewiesen an", row.assigned_to],
        ["Erfasste Seriennummer", row.serial_number],
        ["Erfasstes Modell", row.model_name],
        ["Vorgemerkt am", dateLabel(row.created_at)],
        ["Zuletzt geändert", dateLabel(row.updated_at)],
      ],
    },
  ];
  if (row.platform !== "android") return sections;
  sections.push(
    {
      title: "Registrierung",
      fields: [
        ["Status", stateNames[row.state] || row.state],
        ["Enterprise", row.android_enterprise],
        ["Vorgesehene Richtlinie", row.android_policy],
        ["Codeablauf", dateLabel(row.enrollment_expires_at)],
        ["Widerruf angefordert", dateLabel(row.enrollment_revoke_requested_at)],
        ["Widerruf bestätigt", dateLabel(row.enrollment_revoked_at)],
      ],
    },
    {
      title: "Von Google gemeldeter Stand",
      fields: [
        ["Gerätekennung", row.android_device_name],
        ["Gemeldete Seriennummer", row.reported_serial],
        ["Gemeldetes Modell", row.reported_model],
        ["Android-Version", row.os_version],
        ["Angeforderter Status", row.provider_state],
        ["Angewendeter Status", row.applied_state],
        ["Angewendete Richtlinie", row.applied_policy],
        ["Richtlinie erfüllt", complianceLabel(row.policy_compliant)],
        ["Letzte Gerätemeldung", dateLabel(row.last_seen)],
        ["Zuletzt abgeglichen", dateLabel(row.synced_at)],
      ],
    },
  );
  return sections;
});
function complianceLabel(value) {
  return value == null ? "Unbekannt" : value ? "Ja" : "Nein";
}
function detailHint(row) {
  if (row.platform !== "android")
    return "Apple-Gerät vorgemerkt. Die Apple-Registrierung ist noch nicht verfügbar.";
  if (row.enrollment_revoke_requested_at && !row.enrollment_revoked_at)
    return "Codewiderruf noch unbestätigt. In der Geräteliste den Widerruf erneut prüfen.";
  if (row.state === "planned")
    return "Gerät vorgemerkt. Es wurde noch keine Android-Registrierung begonnen.";
  if (row.state === "enrolling") {
    if (row.enrollment_revoked_at)
      return "Code widerrufen. Eine bereits gestartete Einrichtung kann noch nachlaufen; Gerätestatus abgleichen.";
    if (
      row.enrollment_expires_at &&
      new Date(row.enrollment_expires_at).getTime() <= Date.now()
    )
      return "Die Codefrist ist überschritten. Gerätestatus abgleichen; es wird kein neuer Code automatisch erstellt.";
    return "Registrierung ausstehend. Nach der Einrichtung den Gerätestatus abgleichen.";
  }
  if (row.state !== "managed")
    return "Registrierungsstatus unbekannt. Bestand neu laden.";
  if (row.policy_compliant === false)
    return "Google meldet die Richtlinie als nicht erfüllt. Den gemeldeten Stand und die Richtlinie beim Anbieter prüfen.";
  if (
    row.android_policy &&
    row.applied_policy &&
    row.android_policy !== row.applied_policy
  )
    return "Die angewendete Richtlinie weicht von der bei Registrierung vorgesehenen Richtlinie ab.";
  return "Die Registrierung ist bestätigt. Richtlinien- und Gerätestatus entsprechen dem letzten gespeicherten Abgleich.";
}
function closeDetails() {
  detailRequest++;
  detailOpen.value = false;
  detailID.value = null;
  detail.value = null;
  detailEvents.value = [];
  detailCount.value = 0;
  detailLoading.value = false;
}
async function openDetails(row) {
  closeDetails();
  detailID.value = row.id;
  detailPage.value = 1;
  detailOpen.value = true;
  await loadDetails();
}
async function loadDetails() {
  if (!detailOpen.value || detailID.value == null) return;
  const current = ++detailRequest;
  detailLoading.value = true;
  detailError.value = "";
  detail.value = null;
  detailEvents.value = [];
  const scope = {
    device: detailID.value,
    client: client.value || undefined,
    site: site.value || undefined,
  };
  try {
    const [deviceData, eventData] = await Promise.all([
      fetchMDMDevices(scope),
      fetchMDMEvents({ ...scope, page: detailPage.value }),
    ]);
    if (current !== detailRequest) return;
    if (
      deviceData.results.length !== 1 ||
      deviceData.results[0].id !== detailID.value
    ) {
      detailCount.value = 0;
      detailError.value =
        "Gerät nicht gefunden oder kein Zugriff mehr. Bitte den Bestand neu laden.";
      return;
    }
    detail.value = deviceData.results[0];
    detailEvents.value = eventData.results;
    detailCount.value = eventData.count;
  } catch (err) {
    if (current === detailRequest) {
      detailCount.value = 0;
      detailError.value = message(err);
    }
  } finally {
    if (current === detailRequest) detailLoading.value = false;
  }
}
function changes(row) {
  const labels = {
    enrollment_revoke_requested_at: "Codewiderruf angefordert",
    enrollment_revoked_at: "Codewiderruf bestätigt",
    state: "Status",
    provider_state: "Google-Status",
    applied_state: "Angewendeter Status",
    applied_policy: "Angewendete Richtlinie",
    reported_serial: "Gemeldete Seriennummer",
    reported_model: "Gemeldetes Modell",
    os_version: "Android-Version",
    policy_compliant: "Richtlinie erfüllt",
    last_seen: "Letzte Gerätemeldung",
    synced_at: "Abgeglichen",
    name: "Bezeichnung",
    platform: "Plattform",
    serial_number: "Seriennummer",
    model_name: "Modell",
    assigned_to: "Zugewiesen an",
  };
  return Object.entries(labels)
    .filter(([key]) => row.before_value[key] !== row.after_value[key])
    .map(
      ([key, label]) =>
        `${label}: ${eventValue(key, row.before_value[key])} → ${eventValue(key, row.after_value[key])}`,
    );
}
function eventValue(key, value) {
  if (key === "policy_compliant") return complianceLabel(value);
  if (key === "state") return stateNames[value] || value || "–";
  if (key === "platform") return platformNames[value] || value || "–";
  if (key.endsWith("_at") || key === "last_seen") return dateLabel(value);
  return value === "" ? "–" : (value ?? "–");
}
function message(err) {
  const data = err.response?.data;
  if (err.response?.status === 403)
    return "Keine Berechtigung für die mobile Geräteverwaltung.";
  return (
    data?.detail ||
    Object.values(data || {})
      .flat()
      .find((v) => typeof v === "string") ||
    "Die Anfrage ist fehlgeschlagen. Bitte erneut versuchen."
  );
}
async function load() {
  const current = ++request;
  loading.value = true;
  error.value = "";
  devices.value = [];
  events.value = [];
  const scope = {
    client: client.value || undefined,
    site: site.value || undefined,
  };
  try {
    const [settings, deviceData, eventData] = await Promise.all([
      fetchMDMOptions(),
      fetchMDMDevices({ ...scope, page: devicePage.value }),
      fetchMDMEvents({ ...scope, page: eventPage.value }),
    ]);
    if (current !== request) return;
    options.value = settings;
    devices.value = deviceData.results;
    events.value = eventData.results;
    deviceCount.value = deviceData.count;
    eventCount.value = eventData.count;
  } catch (err) {
    if (current === request) {
      options.value = null;
      closeDetails();
      closeQR();
      closeSetup();
      error.value = message(err);
    }
  } finally {
    if (current === request) loading.value = false;
  }
}
function changeScope() {
  closeDetails();
  closeQR();
  devicePage.value = eventPage.value = 1;
  deviceCount.value = eventCount.value = 0;
  load();
}
function changeClient() {
  site.value = null;
  changeScope();
}
function edit(row) {
  editingID.value = row?.id || null;
  form.value = {
    site_id: row?.site_id || site.value || null,
    platform: row?.platform || "android",
    name: row?.name || "",
    serial_number: row?.serial_number || "",
    model_name: row?.model_name || "",
    assigned_to: row?.assigned_to || "",
    ...(row ? { version: row.version } : {}),
  };
  formError.value = "";
  formOpen.value = true;
}
async function save() {
  saving.value = true;
  formError.value = "";
  try {
    await saveMDMDevice(editingID.value, form.value);
    formOpen.value = false;
    notifySuccess("Vormerkung gespeichert");
    changeScope();
  } catch (err) {
    formError.value = message(err);
  } finally {
    saving.value = false;
  }
}
function remove(row) {
  $q.dialog({
    title: "Vormerkung entfernen",
    message: `„${row.name}“ aus dem vorbereiteten Bestand entfernen? Auf dem Gerät wird nichts gelöscht. Das Änderungsprotokoll bleibt erhalten.`,
    cancel: true,
    persistent: true,
  }).onOk(async () => {
    loading.value = true;
    try {
      await deleteMDMDevice(row.id, row.version);
      notifySuccess("Vormerkung entfernt");
      changeScope();
    } catch (err) {
      error.value = message(err);
      loading.value = false;
    }
  });
}
function closeSetup() {
  setupRequest++;
  connectionOpen.value = false;
  credentialFile.value = null;
  setupStatus.value = null;
  enterpriseChoices.value = [];
  policyChoices.value = [];
  setupLoading.value = false;
}
async function openConnection() {
  closeSetup();
  connectionForm.value = { client_id: client.value, enterprise_name: "", policy_name: "" };
  connectionError.value = "";
  setupStep.value = 1;
  connectionOpen.value = true;
  setupLoading.value = true;
  const current = ++setupRequest;
  try {
    const status = await fetchMDMAndroidSetup();
    if (current === setupRequest) setupStatus.value = status;
  } catch (err) {
    if (current === setupRequest) connectionError.value = message(err);
  } finally {
    if (current === setupRequest) setupLoading.value = false;
  }
}
async function uploadGoogleAccess() {
  if (busy.value || !credentialFile.value || !setupStatus.value?.can_upload) return;
  busy.value = true;
  connectionError.value = "";
  const current = setupRequest;
  try {
    if (credentialFile.value.size > 65536) throw new Error("Invalid file");
    let credentials;
    try { credentials = JSON.parse(await credentialFile.value.text()); }
    catch { connectionError.value = "Die Datei ist keine gültige JSON-Datei. Bitte den Google-Servicekonto-Schlüssel auswählen."; return; }
    const status = await saveMDMAndroidSetup(credentials);
    if (current !== setupRequest) return;
    setupStatus.value = status;
    notifySuccess("Google-Zugang geprüft und gespeichert");
    await load();
  } catch (err) {
    if (current === setupRequest) {
      connectionError.value = message(err);
      // A lost response may still have saved the first setup; refresh status before retrying.
      try { const status = await fetchMDMAndroidSetup(); if (current === setupRequest) setupStatus.value = status; } catch { /* Original error stays visible. */ }
    }
  } finally {
    credentialFile.value = null;
    busy.value = false;
  }
}
async function loadAndroidEnterprises() {
  if (setupLoading.value || busy.value || !setupStatus.value?.configured) return;
  const current = ++setupRequest;
  setupLoading.value = true;
  connectionError.value = "";
  enterpriseChoices.value = [];
  connectionForm.value.enterprise_name = connectionForm.value.policy_name = "";
  policyChoices.value = [];
  setupStep.value = 2;
  try {
    const result = await fetchMDMAndroidEnterprises();
    if (current === setupRequest) enterpriseChoices.value = result.results;
  } catch (err) {
    if (current === setupRequest) connectionError.value = message(err);
  } finally {
    if (current === setupRequest) setupLoading.value = false;
  }
}
function resetSetupCustomer() {
  setupRequest++;
  connectionForm.value.enterprise_name = connectionForm.value.policy_name = "";
  policyChoices.value = [];
  connectionError.value = "";
  setupLoading.value = false;
}
async function loadAndroidPolicies() {
  const current = ++setupRequest;
  connectionForm.value.policy_name = "";
  policyChoices.value = [];
  connectionError.value = "";
  const enterprise = connectionForm.value.enterprise_name;
  if (!enterprise) return;
  setupLoading.value = true;
  try {
    const result = await fetchMDMAndroidPolicies(enterprise);
    if (current === setupRequest) policyChoices.value = result.results;
  } catch (err) {
    if (current === setupRequest) connectionError.value = message(err);
  } finally {
    if (current === setupRequest) setupLoading.value = false;
  }
}
async function connectAndroid() {
  if (busy.value || setupLoading.value || setupConnection.value) return;
  busy.value = true;
  connectionError.value = "";
  const current = setupRequest;
  try {
    await connectMDMAndroid({ ...connectionForm.value });
    if (!disposed && current === setupRequest) {
      await load();
      if (current === setupRequest && setupConnection.value) setupStep.value = 3;
    }
  } catch (err) {
    if (current === setupRequest) connectionError.value = message(err);
  } finally {
    busy.value = false;
  }
}
function setupFirstDevice() {
  if (!setupConnection.value) return;
  const selected = connectionForm.value.client_id;
  client.value = selected;
  site.value = null;
  closeSetup();
  changeScope();
  edit();
  form.value.platform = "android";
  const matching = options.value.sites.filter((entry) => entry.client_id === selected);
  if (matching.length === 1) form.value.site_id = matching[0].id;
}
function closeQR() {
  qrRequest++;
  clearTimeout(qrTimer);
  qrImage.value = "";
  qrOpen.value = false;
}
async function enroll(row) {
  if (busy.value) return;
  closeQR();
  const current = ++qrRequest;
  qrDevice.value = row.name;
  qrPolicy.value = row.android_policy || connectionFor(row)?.policy_name;
  qrError.value = "";
  qrOpen.value = true;
  busy.value = true;
  try {
    const code = await enrollMDMAndroid(row);
    const image = await QRCode.toDataURL(code.qr_code, {
      width: 360,
      margin: 4,
    });
    if (current !== qrRequest) return;
    const remaining = new Date(code.expires_at).getTime() - Date.now();
    if (!(remaining > 0 && remaining <= 66 * 60 * 1000))
      throw new Error("Expired code");
    qrImage.value = image;
    qrExpires.value = code.expires_at;
    qrTimer = setTimeout(() => {
      qrImage.value = "";
      qrError.value = "Code abgelaufen. Bitte den Gerätestatus abgleichen.";
    }, remaining);
  } catch (err) {
    if (current === qrRequest) qrError.value = message(err);
  } finally {
    busy.value = false;
    if (!disposed) await load();
  }
}
async function sync(row) {
  if (busy.value) return;
  busy.value = true;
  let failure = "";
  try {
    const result = await syncMDMAndroid(row.id);
    notifySuccess(
      result.registered
        ? "Gerätestatus abgeglichen"
        : "Google hat noch keine Registrierung für dieses Gerät gemeldet",
    );
  } catch (err) {
    failure = message(err);
  } finally {
    if (!disposed) {
      await load();
      if (failure) error.value = failure;
    }
    busy.value = false;
  }
}
function revoke(row) {
  if (busy.value) return;
  $q.dialog({
    title: row.enrollment_revoke_requested_at
      ? "Codewiderruf erneut prüfen"
      : "Registrierungscode widerrufen",
    message: `Code für „${row.name}“ bei Google ungültig machen? Eine bereits gestartete Einrichtung kann noch abgeschlossen werden. Der Geräteeintrag bleibt für den Statusabgleich erhalten. Auf dem Gerät wird nichts gelöscht und kein neuer Code erstellt.`,
    cancel: true,
    persistent: true,
  }).onOk(async () => {
    if (busy.value || disposed) return;
    closeQR();
    busy.value = true;
    let failure = "";
    try {
      await revokeMDMAndroid(row);
      notifySuccess(
        "Registrierungscode ist ungültig. Gerätestatus bei Bedarf weiter abgleichen.",
      );
    } catch (err) {
      failure = message(err);
    } finally {
      if (!disposed) {
        await load();
        if (failure) error.value = failure;
      }
      busy.value = false;
    }
  });
}
onMounted(load);
onBeforeUnmount(() => {
  disposed = true;
  closeSetup();
  closeDetails();
  closeQR();
  request++;
});
</script>

<style scoped>
/* Quasar's unlayered heading rules otherwise override Tailwind's type scale. */
.mdm-surface h1,
.mdm-surface h2,
.mdm-surface h3 {
  margin: 0;
  font-size: 1.125rem;
  font-weight: 600;
  line-height: 1.4;
  letter-spacing: -0.015em;
  text-wrap: balance;
}
.mdm-surface h3,
.mdm-platform h2 {
  font-size: 1rem;
}
.mdm-surface p,
.mdm-surface li {
  line-height: 1.6;
  text-wrap: pretty;
}
.mdm-surface :deep(button) {
  min-width: 44px;
  min-height: 44px;
  transition: background-color 150ms ease-out, box-shadow 150ms ease-out;
}
.mdm-surface :deep(button:focus-visible),
.mdm-surface a:focus-visible {
  outline: 2px solid var(--brand);
  outline-offset: 3px;
}
.mdm-status,
.mdm-surface :deep(.q-pagination) {
  font-variant-numeric: tabular-nums;
}
.mdm-status {
  color: var(--muted-foreground);
}
.mdm-empty {
  display: grid;
  justify-items: center;
  gap: 12px;
  width: 100%;
  padding: 40px 16px;
  text-align: center;
  color: var(--muted-foreground);
}
.mdm-empty strong {
  color: var(--foreground);
}
.mdm-empty p {
  max-width: 48ch;
  margin: 0;
}
.mdm-setup {
  width: 720px;
  max-width: calc(100vw - 32px);
  border-radius: 16px;
  border: 1px solid var(--border);
  background: var(--card);
  box-shadow: 0 8px 24px rgb(0 0 0 / 12%), 0 24px 64px rgb(0 0 0 / 16%);
}
.mdm-setup-heading {
  padding: 24px 24px 20px;
  border-bottom: 1px solid var(--border);
}
.mdm-setup-heading h2 {
  font-size: 1.375rem;
}
.mdm-setup-heading p {
  margin: 8px 0 0;
  max-width: 56ch;
  color: var(--muted-foreground);
}
.mdm-setup-content {
  padding: 0 24px;
}
.mdm-loading {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 16px 0;
}
.mdm-setup-error {
  margin: 16px 0;
  padding: 12px;
  border: 1px solid currentColor;
  border-radius: 8px;
  overflow-wrap: anywhere;
}
.mdm-steps {
  background: transparent;
  color: inherit;
}
.mdm-steps :deep(.q-stepper__tab) {
  padding: 20px 8px;
  min-height: 88px;
}
.mdm-steps :deep(.q-stepper__title) {
  font-size: 13px;
  line-height: 1.4;
  text-wrap: balance;
}
.mdm-steps :deep(.q-stepper__step-inner) {
  padding: 12px 0 24px;
}
.mdm-steps :deep(.q-field__control) {
  border-radius: 8px;
}
.mdm-steps p {
  margin-bottom: 0;
  overflow-wrap: anywhere;
}
.mdm-help-link {
  display: inline-flex;
  align-items: center;
  min-height: 44px;
  text-underline-offset: 4px;
}
.mdm-setup-footer {
  justify-content: flex-end;
  padding: 12px 24px;
  border-top: 1px solid var(--border);
}
@media (max-width: 599px) {
  .mdm-steps :deep(.q-stepper__header) {
    flex-wrap: nowrap;
  }
  .mdm-steps :deep(.q-stepper__tab) {
    min-width: 0;
    flex: 1 1 0;
  }
  .mdm-steps :deep(.q-stepper__title) {
    font-size: 12px;
  }
  .mdm-toolbar > :deep(.q-field) {
    width: 100%;
    min-width: 0;
  }
  .mdm-setup-heading {
    padding: 20px 16px 16px;
  }
  .mdm-setup-content {
    padding: 0 16px;
  }
  .mdm-setup-footer {
    padding: 12px 16px;
  }
  .mdm-steps :deep(button) {
    width: 100%;
    white-space: normal;
    height: auto;
  }
}
@media (prefers-reduced-motion: reduce) {
  .mdm-surface :deep(button) {
    transition: none;
  }
}
</style>
