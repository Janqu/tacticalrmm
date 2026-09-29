<template>
  <Card class="qdt-settings-card" style="min-width: 60vw">
    <q-splitter v-model="splitterModel">
      <template v-slot:before>
        <div class="qdt-settings-tabs" role="tablist" aria-orientation="vertical">
          <button
            v-for="t in tabDefs"
            :key="t.value"
            type="button"
            role="tab"
            :aria-selected="tab === t.value"
            :class="[
              'qdt-settings-tab',
              tab === t.value && 'qdt-settings-tab--active',
            ]"
            @click="tab = t.value"
          >
            <component :is="t.icon" class="h-3.5 w-3.5 shrink-0" />
            <span class="truncate">{{ t.label }}</span>
          </button>
        </div>
      </template>
      <template v-slot:after>
        <q-form @submit.prevent="editSettings">
          <q-bar class="bg-transparent text-foreground qdt-settings-header">
            <Settings class="h-4 w-4 text-muted-foreground" />
            <span class="text-base font-semibold tracking-tight">
              Global Settings
            </span>
            <q-space />
            <UiButton
              variant="ghost"
              size="icon"
              v-close-popup
              aria-label="Close dialog"
            >
              <X class="h-4 w-4" />
            </UiButton>
          </q-bar>
          <Separator />
          <q-scroll-area :thumb-style="thumbStyle" style="height: 60vh">
            <q-tab-panels
              v-model="tab"
              animated
              transition-prev="jump-up"
              transition-next="jump-up"
            >
                <!-- general -->             <q-tab-panel name="general">
                <div class="text-subtitle2">General</div>
                <q-separator />
                <CardHeader class="row">
                  <Tooltip :content="&quot;Runs at 35mins past every hour &quot;">
                    <template #trigger>
                    <q-checkbox
                    v-model="settings.agent_auto_update"
                    label="Enable agent automatic self update" />
                    </template>
                  </Tooltip>
                </CardHeader>
                <CardContent v-if="!hosted" class="row">
                  <Tooltip>
                    <template #trigger>
                    <q-checkbox
                    v-model="settings.enable_server_scripts"
                    label="Enable server side scripts" />
                    </template>
                  </Tooltip>
                  <UiButton
                    variant="ghost"
                    size="icon"
                    class="q-ml-sm"
                    aria-label="Security implications"
                    @click="
                      openURL(
                        'https://docs.tacticalrmm.com/functions/permissions/#permissions-with-extra-security-implications',
                      )
                    "
                  >
                    <AlertTriangle class="h-4 w-4 text-amber-500" />
                  </UiButton>
                </CardContent>
                <CardContent v-if="!hosted" class="row">
                  <Tooltip :content="&quot;Enable the web terminal&quot;">
                    <template #trigger>
                    <q-checkbox
                    v-model="settings.enable_server_webterminal"
                    label="Enable web terminal" />
                    </template>
                  </Tooltip>
                  <UiButton
                    variant="ghost"
                    size="icon"
                    class="q-ml-sm"
                    aria-label="Security implications"
                    @click="
                      openURL(
                        'https://docs.tacticalrmm.com/functions/permissions/#permissions-with-extra-security-implications',
                      )
                    "
                  >
                    <AlertTriangle class="h-4 w-4 text-amber-500" />
                  </UiButton>
                </CardContent>
                <CardContent class="row">
                  <div class="col-4">Default agent timezone:</div>
                  <div class="col-2"></div>
                  <tactical-dropdown
                    filterable
                    outlined
                    dense
                    options-dense
                    v-model="settings.default_time_zone"
                    :options="allTimezones"
                    class="col-6"
                  />
                </CardContent>
                <CardContent class="row">
                  <div class="col-4">Default date format:</div>
                  <div class="col-2"></div>
                  <q-input
                    outlined
                    dense
                    v-model="settings.date_format"
                    class="col-6"
                  >
                    <template v-slot:after>
                      <UiButton
                        variant="ghost"
                        size="icon"
                        aria-label="Formatting options"
                        @click="
                          openURL(
                            'https://quasar.dev/quasar-utils/date-utils#format-for-display',
                          )
                        "
                      >
                        <Info class="h-4 w-4" />
                      </UiButton>
                    </template>
                  </q-input>
                </CardContent>
                <CardContent class="row">
                  <div class="col-4">Default server policy:</div>
                  <div class="col-2"></div>
                  <q-select
                    clearable
                    map-options
                    emit-value
                    outlined
                    dense
                    options-dense
                    v-model="settings.server_policy"
                    :options="policies"
                    class="col-6"
                  />
                </CardContent>
                <CardContent class="row">
                  <div class="col-4">Default workstation policy:</div>
                  <div class="col-2"></div>
                  <q-select
                    clearable
                    map-options
                    emit-value
                    outlined
                    dense
                    options-dense
                    v-model="settings.workstation_policy"
                    :options="policies"
                    class="col-6"
                  />
                </CardContent>
                <CardContent class="row">
                  <div class="col-4">Default alert template:</div>
                  <div class="col-2"></div>
                  <q-select
                    clearable
                    map-options
                    emit-value
                    outlined
                    dense
                    options-dense
                    v-model="settings.alert_template"
                    :options="alertTemplateOptions"
                    class="col-6"
                  />
                </CardContent>
                <CardContent class="row">
                  <div class="col-4 flex items-center">
                    Receive notifications on:
                  </div>
                  <div class="col-2"></div>
                  <q-checkbox
                    dense
                    v-model="settings.notify_on_info_alerts"
                    class="col-3"
                    label="Informational Alerts"
                  />
                  <q-checkbox
                    dense
                    v-model="settings.notify_on_warning_alerts"
                    class="col-3"
                    label="Warning Alerts"
                  />
                </CardContent>
                <CardContent class="row">
                  <div class="col-4">Agent Debug Level:</div>
                  <div class="col-2"></div>
                  <q-select
                    emit-value
                    map-options
                    outlined
                    dense
                    options-dense
                    v-model="settings.agent_debug_level"
                    :options="logLevelOptions"
                    class="col-6"
                  />
                </CardContent>
                <CardContent class="row">
                  <div class="col-4">
                    Clear faults on agents that haven't checked in after (days):
                  </div>
                  <div class="col-2"></div>
                  <q-input
                    hint="Setting this value to 0 disables this feature"
                    outlined
                    dense
                    v-model.number="settings.clear_faults_days"
                    class="col-6"
                    :rules="[(val) => val >= 0 || 'Minimum is 0']"
                  />
                </CardContent>
                <CardContent class="row items-start content-between">
                  <div class="col-6">Terminal Experience</div>
                  <div class="col-6">
                    <q-option-group
                      class="q-gutter-lg"
                      v-model="settings.terminal_mode"
                      :options="terminalModeOptions"
                      type="radio"
                      inline
                      dense
                    />
                  </div>
                </CardContent>
                <CardContent class="row items-start content-between">
                  <div class="col-6">Windows Default Terminal</div>
                  <div class="col-6">
                    <q-option-group
                      class="q-gutter-lg"
                      v-model="settings.default_shell_windows"
                      :options="windowsShellOptions"
                      type="radio"
                      inline
                      dense
                    />
                    <q-input
                      v-if="settings.default_shell_windows === 'custom'"
                      v-model="settings.default_shell_windows_custom"
                      class="q-mt-md"
                      dense
                      outlined
                      placeholder="Enter custom shell path"
                      bottom-slots
                    >
                      <template v-slot:hint>
                        <span style="font-size: 1.2em">
                          Enter custom shell path (e.g. C:\Program
                          Files\PowerShell\7\pwsh.exe)
                        </span>
                      </template>
                    </q-input>
                  </div>
                </CardContent>
                <CardContent class="row items-start content-between">
                  <div class="col-6">Linux Default Terminal</div>
                  <div class="col-6">
                    <q-option-group
                      class="q-gutter-lg"
                      v-model="settings.default_shell_linux"
                      :options="linuxShellOptions"
                      type="radio"
                      inline
                      dense
                    />
                    <q-input
                      v-if="settings.default_shell_linux === 'custom'"
                      v-model="settings.default_shell_linux_custom"
                      class="q-mt-md"
                      dense
                      outlined
                      placeholder="Enter custom shell path (e.g. /usr/bin/fish)"
                    />
                  </div>
                </CardContent>
                <CardContent class="row items-start content-between">
                  <div class="col-6">macOS Default Terminal</div>
                  <div class="col-6">
                    <q-option-group
                      class="q-gutter-lg"
                      v-model="settings.default_shell_darwin"
                      :options="darwinShellOptions"
                      type="radio"
                      inline
                      dense
                    />
                    <q-input
                      v-if="settings.default_shell_darwin === 'custom'"
                      v-model="settings.default_shell_darwin_custom"
                      class="q-mt-md"
                      dense
                      outlined
                      placeholder="Enter custom shell path (e.g. /bin/zsh)"
                    />
                  </div>
                </CardContent>
                <CardContent class="row items-center">
                  <div class="col-4">Reset Patch Policy on Agents:</div>
                  <div class="col-2"></div>
                  <UiButton variant="destructive" @click="showResetPatchPolicy">
                    <RefreshCw class="h-4 w-4" />
                    Reset
                  </UiButton>
                </CardContent>
              </q-tab-panel>
                <!-- email alerts -->             <q-tab-panel name="emailalerts">
                <div class="text-subtitle2 row items-center">
                  <div>Email Alert Routing</div>
                  <q-space />
                  <UiButton variant="outline" size="sm" @click="toggleAddEmail">
                    <Plus class="h-4 w-4" />
                    Add emails
                  </UiButton>
                </div>
                <q-separator />
                <CardContent class="row">
                  <div class="col-3">Recipients</div>
                  <div class="col-4"></div>
                  <div class="col-5">
                    <q-list
                      dense
                      v-if="
                        ready && settings.email_alert_recipients.length !== 0
                      "
                    >
                      <q-item
                        v-for="email in settings.email_alert_recipients"
                        :key="email"
                        clickable
                        v-ripple
                        @click="removeEmail(email)"
                      >
                        <q-item-section>
                          <q-item-label>{{ email }}</q-item-label>
                        </q-item-section>
                        <q-item-section side>
                          <Trash2 class="h-4 w-4 text-destructive" />
                        </q-item-section>
                      </q-item>
                    </q-list>
                    <q-list v-else>
                      <q-item-section>
                        <q-item-label>No recipients</q-item-label>
                      </q-item-section>
                    </q-list>
                  </div>
                </CardContent>
                  <!-- smtp -->               <div class="text-subtitle2">SMTP Settings</div>
                <q-separator />
                <CardContent class="row">
                  <div class="col-2">From email:</div>
                  <div class="col-4"></div>
                  <q-input
                    outlined
                    dense
                    v-model="settings.smtp_from_email"
                    class="col-6 q-pa-none"
                    :rules="[(val) => isValidEmail(val) || 'Invalid email']"
                  />
                </CardContent>
                <CardContent class="row">
                  <div class="col-2">From name:</div>
                  <div class="col-4"></div>
                  <q-input
                    outlined
                    dense
                    v-model="settings.smtp_from_name"
                    class="col-6 q-pa-none"
                  />
                </CardContent>
                <CardContent class="row">
                  <div class="col-2">Host:</div>
                  <div class="col-4"></div>
                  <q-input
                    outlined
                    dense
                    v-model="settings.smtp_host"
                    class="col-6 q-pa-none"
                  />
                </CardContent>
                <CardContent class="row">
                  <div class="col-2">Port:</div>
                  <div class="col-4"></div>
                  <q-input
                    dense
                    v-model.number="settings.smtp_port"
                    type="number"
                    filled
                    class="q-pa-none"
                    :rules="[
                      (val) => (val > 0 && val <= 65535) || 'Invalid Port',
                    ]"
                  />
                </CardContent>
                <CardContent class="row">
                  <q-checkbox
                    v-model="settings.smtp_requires_auth"
                    label="My Server Requires Authentication"
                    class="q-pa-none"
                  />
                </CardContent>
                <CardContent class="row" v-show="settings.smtp_requires_auth">
                  <div class="col-2">Username:</div>
                  <div class="col-4"></div>
                  <q-input
                    outlined
                    dense
                    v-model="settings.smtp_host_user"
                    class="col-6 q-pa-none"
                  />
                </CardContent>
                <CardContent class="row" v-show="settings.smtp_requires_auth">
                  <div class="col-2">Password:</div>
                  <div class="col-4"></div>
                  <q-input
                    outlined
                    dense
                    class="col-6 q-pa-none"
                    v-model="settings.smtp_host_password"
                    :type="isPwd ? 'password' : 'text'"
                  >
                    <template v-slot:append>
                      <component :is="isPwd ? 'visibility_off' : 'visibility'" class="cursor-pointer" @click="isPwd = !isPwd" />
                    </template>
                  </q-input>
                </CardContent>
              </q-tab-panel>
                <!-- twilio sms alerts -->             <q-tab-panel name="smsalerts">
                <div class="text-subtitle2 row items-center">
                  <div>SMS Alert Routing</div>
                  <q-space />
                  <UiButton variant="outline" size="sm" @click="toggleAddSMSNumber">
                    <Plus class="h-4 w-4" />
                    Add numbers
                  </UiButton>
                </div>
                <q-separator />
                <CardContent class="row">
                  <div class="col-3">Recipients</div>
                  <div class="col-4"></div>
                  <div class="col-5">
                    <q-list
                      dense
                      v-if="ready && settings.sms_alert_recipients.length !== 0"
                    >
                      <q-item
                        v-for="num in settings.sms_alert_recipients"
                        :key="num"
                        clickable
                        v-ripple
                        @click="removeSMSNumber(num)"
                      >
                        <q-item-section>
                          <q-item-label>{{ num }}</q-item-label>
                        </q-item-section>
                        <q-item-section side>
                          <Trash2 class="h-4 w-4 text-destructive" />
                        </q-item-section>
                      </q-item>
                    </q-list>
                    <q-list v-else>
                      <q-item-section>
                        <q-item-label>No recipients</q-item-label>
                      </q-item-section>
                    </q-list>
                  </div>
                </CardContent>
                  <!-- smtp -->               <div class="text-subtitle2">Twilio Settings</div>
                <q-separator />
                <CardContent class="row">
                  <div class="col-3">Twilio Number:</div>
                  <div class="col-3"></div>
                  <q-input
                    outlined
                    dense
                    v-model="settings.twilio_number"
                    class="col-6 q-pa-none"
                    placeholder="+12131231234"
                  />
                </CardContent>
                <CardContent class="row">
                  <div class="col-3">Twilio Account SID:</div>
                  <div class="col-3"></div>
                  <q-input
                    outlined
                    dense
                    v-model="settings.twilio_account_sid"
                    class="col-6 q-pa-none"
                  />
                </CardContent>
                <CardContent class="row">
                  <div class="col-3">Twilio Auth Token:</div>
                  <div class="col-3"></div>
                  <q-input
                    outlined
                    dense
                    v-model="settings.twilio_auth_token"
                    class="col-6 q-pa-none"
                  />
                </CardContent>
              </q-tab-panel>
                <!-- meshcentral -->             <q-tab-panel name="meshcentral">
                <div class="text-subtitle2">MeshCentral Settings</div>
                <q-separator />
                <CardContent class="row" v-if="!hosted">
                  <div class="col-4">Username:</div>
                  <div class="col-2"></div>
                  <q-input
                    dense
                    outlined
                    v-model="settings.mesh_username"
                    class="col-6"
                    :rules="[
                      (val) =>
                        (val == val.toLowerCase() &&
                          val != val.toUpperCase()) ||
                        'Username must be all lowercase',
                    ]"
                  />
                </CardContent>
                <CardContent class="row" v-if="!hosted">
                  <div class="col-4">Mesh Site:</div>
                  <div class="col-2"></div>
                  <q-input
                    dense
                    outlined
                    v-model="settings.mesh_site"
                    class="col-6"
                  />
                </CardContent>
                <CardContent class="row" v-if="!hosted">
                  <div class="col-4">Mesh Token:</div>
                  <div class="col-2"></div>
                  <q-input
                    dense
                    outlined
                    v-model="settings.mesh_token"
                    class="col-6"
                  />
                </CardContent>
                <CardContent class="row" v-if="!hosted">
                  <div class="col-4">Mesh Device Group Name:</div>
                  <div class="col-2"></div>
                  <q-input
                    dense
                    outlined
                    v-model="settings.mesh_device_group"
                    class="col-6"
                  />
                </CardContent>
                <CardContent class="row" v-if="!hosted">
                  <div class="col-4 flex items-center">
                    Sync Mesh Perms with TRMM:
                    <Tooltip>
                      <template #trigger>
                      <Info class="h-4 w-4 cursor-pointer" right
                       />
                      </template>
                    </Tooltip>
                  </div>
                  <div class="col-2"></div>
                  <q-checkbox
                    dense
                    :model-value="settings.sync_mesh_with_trmm"
                    @update:model-value="confirmSyncChange"
                    class="col-6"
                  />
                </CardContent>

                <CardContent class="row items-center">
                  <div class="col-4 flex items-center">
                    Company Name:
                    <Tooltip>
                      <template #trigger>
                      <Info class="h-4 w-4 q-ml-sm cursor-pointer" />
                      </template>
                    </Tooltip>
                  </div>

                  <div class="col-2"></div>

                  <q-input
                    dense
                    outlined
                    v-model="settings.mesh_company_name"
                    class="col-6"
                  >
                  </q-input>
                </CardContent>
              </q-tab-panel>

                <!-- custom fields -->             <q-tab-panel name="customfields">
                <CustomFields />
              </q-tab-panel>

                <!-- key store -->             <q-tab-panel name="keystore">
                <KeyStoreTable />
              </q-tab-panel>

                <!-- url actions -->             <q-tab-panel name="urlactions">
                <URLActionsTable type="web" />
              </q-tab-panel>

                <!-- web hooks -->             <q-tab-panel name="webhooks">
                <URLActionsTable type="rest" />
              </q-tab-panel>

                <!-- retention -->             <q-tab-panel name="retention">
                <CardContent class="row">
                  <div class="col-4">Check History (days):</div>
                  <div class="col-2"></div>
                  <q-input
                    dense
                    outlined
                    v-model="settings.check_history_prune_days"
                    class="col-6"
                    hint="Setting this value to 0 disables this feature"
                  />
                </CardContent>
                <CardContent class="row">
                  <div class="col-4">Resolved Alerts (days):</div>
                  <div class="col-2"></div>
                  <q-input
                    dense
                    outlined
                    v-model="settings.resolved_alerts_prune_days"
                    class="col-6"
                    hint="Setting this value to 0 disables this feature"
                  />
                </CardContent>
                <CardContent class="row">
                  <div class="col-4">Agent History (days):</div>
                  <div class="col-2"></div>
                  <q-input
                    dense
                    outlined
                    v-model="settings.agent_history_prune_days"
                    class="col-6"
                    hint="Setting this value to 0 disables this feature"
                  />
                </CardContent>
                <CardContent class="row">
                  <div class="col-4">Debug Logs (days):</div>
                  <div class="col-2"></div>
                  <q-input
                    dense
                    outlined
                    v-model="settings.debug_log_prune_days"
                    class="col-6"
                    hint="Setting this value to 0 disables this feature"
                  />
                </CardContent>
                <CardContent class="row">
                  <div class="col-4">Audit Logs (days):</div>
                  <div class="col-2"></div>
                  <q-input
                    dense
                    outlined
                    v-model="settings.audit_log_prune_days"
                    class="col-6"
                    hint="Setting this value to 0 disables this feature"
                  />
                </CardContent>
                <CardContent class="row">
                  <div class="col-4">Report History (days):</div>
                  <div class="col-2"></div>
                  <q-input
                    dense
                    outlined
                    v-model="settings.report_history_prune_days"
                    class="col-6"
                    hint="Setting this value to 0 disables this feature"
                  />
                </CardContent>
              </q-tab-panel>

              <q-tab-panel name="apikeys">
                <APIKeysTable />
              </q-tab-panel>

                <!-- sso integration -->             <q-tab-panel name="sso">
                <SSOProvidersTable />
              </q-tab-panel>

                <!-- schedules -->             <q-tab-panel name="schedules">
                <ScheduleTable />
              </q-tab-panel>

                <!-- AI / Script Generator -->             <q-tab-panel name="ai">
                <div class="text-subtitle2">AI / Script Generator</div>
                <q-separator />
                <CardContent class="row">
                  <div class="col-4">Provider:</div>
                  <div class="col-2"></div>
                  <q-select
                    dense
                    outlined
                    emit-value
                    map-options
                    v-model="settings.ai_provider"
                    :options="aiProviderOptions"
                    class="col-6"
                  />
                </CardContent>

                <template v-if="settings.ai_provider === 'minimax'">
                  <CardContent class="row">
                    <div class="col-4">MiniMax API Key:</div>
                    <div class="col-2"></div>
                    <q-input
                      dense
                      outlined
                      v-model="settings.minimax_token"
                      class="col-6"
                    />
                  </CardContent>
                  <CardContent class="row">
                    <div class="col-4">MiniMax Model:</div>
                    <div class="col-2"></div>
                    <q-input
                      dense
                      outlined
                      v-model="settings.minimax_model"
                      class="col-6"
                    >
                      <template v-slot:after>
                        <UiButton
                          variant="ghost"
                          size="icon"
                          aria-label="Available options"
                          @click="
                            openURL('https://platform.minimax.io/docs/api-reference/api-overview')
                          "
                        >
                          <Info class="h-4 w-4" />
                        </UiButton>
                      </template>
                    </q-input>
                  </CardContent>
                </template>

                <template v-else>
                  <CardContent class="row">
                    <div class="col-4">API Key:</div>
                    <div class="col-2"></div>
                    <q-input
                      dense
                      outlined
                      v-model="settings.open_ai_token"
                      class="col-6"
                    />
                  </CardContent>
                  <CardFooter class="row">
                    <div class="col-4">Open AI Model:</div>
                    <div class="col-2"></div>
                    <q-input
                      dense
                      outlined
                      v-model="settings.open_ai_model"
                      class="col-6"
                    >
                      <template v-slot:after>
                        <UiButton
                          variant="ghost"
                          size="icon"
                          aria-label="Available options"
                          @click="
                            openURL(
                              'https://platform.openai.com/docs/models/overview',
                            )
                          "
                        >
                          <Info class="h-4 w-4" />
                        </UiButton>
                      </template>
                    </q-input>
                  </CardFooter>
                </template>
              </q-tab-panel>
            </q-tab-panels>
          </q-scroll-area>
          <Separator />
          <div class="qdt-settings-footer flex items-center justify-end gap-2">
            <UiButton
              v-show="
                tab === 'general' ||
                tab === 'emailalerts' ||
                tab === 'smsalerts' ||
                tab === 'meshcentral' ||
                tab === 'retention'
              "
              variant="brand"
              type="submit"
            >
              <Save class="h-4 w-4" />
              Save
            </UiButton>
            <UiButton
              v-show="tab === 'emailalerts'"
              variant="brand"
              type="submit"
              @click="emailTest = true"
            >
              Save and Test Email
            </UiButton>
            <UiButton
              v-show="tab === 'smsalerts'"
              variant="brand"
              type="submit"
              @click="smsTest = true"
            >
              Save and Test SMS
            </UiButton>
          </div>
        </q-form>
      </template>
    </q-splitter>
  </Card>
</template>

<script>
import { openURL } from "quasar";
import {
  X,
  Save,
  RefreshCw,
  Settings,
  Plus,
  Info,
  AlertTriangle,
  Trash2,
  Mail,
  MessageSquare,
  Server,
  ListTree,
  Key,
  Link as LinkIcon,
  Webhook,
  Archive,
  KeyRound,
  Shield,
  Calendar,
  Sparkles,
} from "lucide-vue-next";
import mixins from "@/mixins/mixins";
import ResetPatchPolicy from "@/components/modals/coresettings/ResetPatchPolicy.vue";
import CustomFields from "@/components/modals/coresettings/CustomFields.vue";
import KeyStoreTable from "@/components/modals/coresettings/KeyStoreTable.vue";
import URLActionsTable from "@/components/modals/coresettings/URLActionsTable.vue";
import APIKeysTable from "@/components/core/APIKeysTable.vue";
import SSOProvidersTable from "@/ee/sso/components/SSOProvidersTable.vue";
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import ScheduleTable from "@/core/settings/components/ScheduleTable.vue";
import UiButton from "@/components/ui/Button.vue";
import Separator from "@/components/ui/Separator.vue";
import { useConfigStore } from "@/stores";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";

export default {
  name: "EditCoreSettings",
  emits: ["close"],
  components: {


    CardHeader, CardContent, CardFooter,

    Card,
    CustomFields,
    KeyStoreTable,
    URLActionsTable,
    APIKeysTable,
    SSOProvidersTable,
    TacticalDropdown,
    ScheduleTable,
    UiButton,
    Separator,
    X,
    Save,
    RefreshCw,
    Settings,
    Plus,
    Info,
    AlertTriangle,
    Trash2,
    Mail,
    MessageSquare,
    Server,
    ListTree,
    Key,
    LinkIcon,
    Webhook,
    Archive,
    KeyRound,
    Shield,
    Calendar,
    Sparkles,
  
    Tooltip,},
  mixins: [mixins],
  data() {
    return {
      ready: false,
      policies: [],
      settings: {},
      email: null,
      tab: "general",
      splitterModel: 20,
      isPwd: true,
      allTimezones: [],
      emailTest: false,
      smsTest: false,
      thumbStyle: {
        right: "2px",
        borderRadius: "5px",
        backgroundColor: "#027be3",
        width: "5px",
        opacity: 0.75,
      },
      alertTemplateOptions: [],
      logLevelOptions: [
        { label: "Info", value: "info" },
        { label: "Warning", value: "warning" },
        { label: "Error", value: "error" },
        { label: "Critical", value: "critical" },
      ],
      tabDefs: [
        { value: "general", label: "General", icon: Settings },
        { value: "emailalerts", label: "Email Alerts", icon: Mail },
        { value: "smsalerts", label: "SMS Alerts", icon: MessageSquare },
        { value: "meshcentral", label: "MeshCentral", icon: Server },
        { value: "customfields", label: "Custom Fields", icon: ListTree },
        { value: "keystore", label: "Key Store", icon: Key },
        { value: "urlactions", label: "URL Actions", icon: LinkIcon },
        { value: "webhooks", label: "Web Hooks", icon: Webhook },
        { value: "retention", label: "Retention", icon: Archive },
        { value: "apikeys", label: "API Keys", icon: KeyRound },
        { value: "sso", label: "Single Sign-On (SSO)", icon: Shield },
        { value: "schedules", label: "Schedules", icon: Calendar },
        { value: "ai", label: "AI / Script Generator", icon: Sparkles },
      ],
    };
  },
  computed: {
    hosted() {
      return useConfigStore().hosted;
    },
    aiProviderOptions() {
      return [
        { label: "OpenAI", value: "openai" },
        { label: "MiniMax", value: "minimax" },
      ];
    },
    terminalModeOptions() {
      return [
        { label: "Use new terminal", value: "new" },
        { label: "Use legacy terminal", value: "legacy" },
      ];
    },
    windowsShellOptions() {
      return [
        { label: "CMD", value: "cmd" },
        { label: "PowerShell", value: "powershell" },
        { label: "Custom", value: "custom" },
      ];
    },
    linuxShellOptions() {
      return [
        { label: "Bash", value: "bash" },
        { label: "Custom", value: "custom" },
      ];
    },
    darwinShellOptions() {
      return [
        { label: "Bash", value: "bash" },
        { label: "Custom", value: "custom" },
      ];
    },
  },
  watch: {
    tab(newTab, oldTab) {
      if (oldTab === "sso") {
        this.getCoreSettings();
      }
    },
  },
  methods: {
    openURL(url) {
      openURL(url);
    },
    getCoreSettings() {
      this.$axios.get("/core/settings/").then((r) => {
        this.settings = r.data;
        this.allTimezones = Object.freeze(r.data.all_timezones);
        this.ready = true;
      });
    },
    getPolicies() {
      this.$q.loading.show();
      this.$axios
        .get("/automation/policies/")
        .then((r) => {
          this.policies = r.data.map((policy) => ({
            label: policy.name,
            value: policy.id,
          }));
          this.$q.loading.hide();
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    getAlertTemplates() {
      this.$axios.get("alerts/templates/").then((r) => {
        this.alertTemplateOptions = r.data.map((template) => ({
          label: template.name,
          value: template.id,
        }));
      });
    },
    confirmSyncChange(newValue) {
      this.$q
        .dialog({
          title: "Are you sure?",
          message:
            "This operation may take several minutes to complete in the background and can be very CPU/disk intensive, depending on your hardware and number of agents. Please allow time for the sync to fully complete.",
          ok: { label: "Yes", color: "primary" },
          cancel: { label: "No", color: "negative" },
        })
        .onOk(() => {
          this.settings.sync_mesh_with_trmm = newValue;
        });
    },
    showResetPatchPolicy() {
      this.$q.dialog({
        component: ResetPatchPolicy,
      });
    },
    toggleAddEmail() {
      this.$q
        .dialog({
          title: "Add email",
          prompt: {
            model: "",
            isValid: (val) => this.isValidEmail(val),
            type: "email",
          },
          cancel: true,
          ok: { label: "Add", color: "primary" },
          persistent: false,
        })
        .onOk((data) => {
          this.settings.email_alert_recipients.push(data);
        });
    },
    toggleAddSMSNumber() {
      this.$q
        .dialog({
          title: "Add number",
          message:
            "Use E.164 format: must have the <b>+</b> symbol and <span class='text-red'>country code</span>, followed by the <span class='text-green'>phone number</span> e.g. <b>+<span class='text-red'>1</span><span class='text-green'>2131231234</span></b>",
          prompt: {
            model: "",
          },
          html: true,
          cancel: true,
          ok: { label: "Add", color: "primary" },
          persistent: false,
        })
        .onOk((data) => {
          this.settings.sms_alert_recipients.push(data);
        });
    },
    removeEmail(email) {
      const removed = this.settings.email_alert_recipients.filter(
        (k) => k !== email,
      );
      this.settings.email_alert_recipients = removed;
    },
    removeSMSNumber(num) {
      const removed = this.settings.sms_alert_recipients.filter(
        (k) => k !== num,
      );
      this.settings.sms_alert_recipients = removed;
    },
    editSettings() {
      this.$q.loading.show();
      delete this.settings.all_timezones;
      this.$axios
        .put("/core/settings/", this.settings)
        .then(() => {
          this.$q.loading.hide();
          if (this.emailTest) {
            this.$q.loading.show({ message: "Sending test email..." });
            this.$axios
              .post("/core/emailtest/")
              .then((r) => {
                this.emailTest = false;
                this.$q.loading.hide();
                this.getCoreSettings();
                this.notifySuccess(r.data, 3000);
              })
              .catch(() => {
                this.emailTest = false;
                this.$q.loading.hide();
              });
          } else if (this.smsTest) {
            this.$q.loading.show({ message: "Sending test SMS..." });
            this.$axios
              .post("/core/smstest/")
              .then((r) => {
                this.smsTest = false;
                this.$q.loading.hide();
                this.getCoreSettings();
                this.notifySuccess(r.data, 3000);
              })
              .catch(() => {
                this.smsTest = false;
                this.$q.loading.hide();
              });
          } else {
            this.$emit("close");
            useConfigStore().getDashInfo(false);
            this.notifySuccess("Settings were edited!");
          }
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
  },
  mounted() {
    this.getCoreSettings();
    this.getPolicies();
    this.getAlertTemplates();
  },
};
</script>

<style scoped>
.qdt-settings-card {
  border-radius: 12px;
  overflow: hidden;
}

.qdt-settings-tabs {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 8px;
  border-right: 1px solid var(--border);
  height: 100%;
  min-height: 60vh;
}

.qdt-settings-tab {
  display: inline-flex;
  align-items: center;
  gap: 0.5rem;
  min-height: 40px;
  padding: 0 12px;
  border-radius: 8px;
  font-size: 13px;
  font-weight: 500;
  line-height: 1.2;
  color: var(--muted-foreground);
  background: transparent;
  border: 0;
  cursor: pointer;
  text-align: left;
  transition:
    background-color 120ms ease,
    color 120ms ease;
}

.qdt-settings-tab:hover {
  color: var(--foreground);
  background: var(--accent);
}

.qdt-settings-tab--active {
  color: var(--brand);
  background: color-mix(in oklab, var(--brand) 10%, transparent);
}

body.body--dark .qdt-settings-tab--active {
  background: color-mix(in oklab, var(--brand) 16%, transparent);
}

.qdt-settings-tab:focus-visible {
  outline: 2px solid var(--ring);
  outline-offset: 2px;
}

.qdt-settings-header {
  min-height: 52px;
  padding: 0.75rem 1rem;
}

.qdt-settings-header :deep(.q-bar) {
  background: transparent;
  color: var(--foreground);
}

.qdt-settings-footer {
  padding: 0.75rem 1rem;
  min-height: 60px;
}
</style>