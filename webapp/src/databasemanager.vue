<template>
  <div class="dbm-container">
    <!-- Top Connection Bar -->
    <div class="dbm-toolbar">
      <Select
        v-model:value="activeConnId"
        :placeholder="$t('Select Connection')"
        style="width: 230px"
        @change="onConnectionChange"
      >
        <SelectOption v-for="c in connections" :key="c.id" :value="c.id">
          {{ c.name }} ({{ c.driver }})
        </SelectOption>
      </Select>

      <Select
        v-if="activeConnId && databases.length > 0"
        v-model:value="activeDatabase"
        :placeholder="$t('Select Database')"
        style="width: 200px"
        @change="onDatabaseChange"
      >
        <SelectOption v-for="db in databases" :key="db" :value="db">
          {{ db }}
        </SelectOption>
      </Select>

      <Button type="primary" @click="openConnModal">
        <template #icon><PlusOutlined /></template>
        {{ $t("New Connection") }}
      </Button>

      <Button v-if="activeConnId" @click="refreshAll">
        <template #icon><ReloadOutlined /></template>
        {{ $t("Refresh") }}
      </Button>

      <Button v-if="activeConnId" danger @click="deleteConnection(activeConnId)">
        <template #icon><DeleteOutlined /></template>
        {{ $t("Delete") }}
      </Button>
    </div>

    <!-- Navigation Tabs -->
    <Tabs v-model:activeKey="activeTab" type="card">
      <!-- TAB 1: QUERY & SIMPLE DATA VIEWER -->
      <TabPane key="query" :tab="$t('Query & Data')">
        <div class="dbm-workspace">
          <!-- Sidebar: Tables -->
          <div class="dbm-sidebar">
            <div class="dbm-sidebar-header">
              <TableOutlined /> {{ $t("Tables") }} ({{ tables.length }})
            </div>
            <div v-if="loadingTables" class="dbm-empty">{{ $t("Loading...") }}</div>
            <div v-else-if="tables.length === 0" class="dbm-empty">
              {{ $t("No tables found") }}
            </div>
            <ul v-else class="dbm-table-list">
              <li
                v-for="tbl in tables"
                :key="tbl"
                :class="['dbm-table-item', selectedTable === tbl ? 'active' : '']"
                @click="selectTable(tbl)"
              >
                <TableOutlined />
                <span>{{ tbl }}</span>
              </li>
            </ul>
          </div>

          <!-- Main: SQL Editor & Simple Data Grid -->
          <div class="dbm-main">
            <div class="dbm-editor-bar">
              <span class="dbm-hint">SQL Query (Ctrl+Enter / Cmd+Enter)</span>
              <Button
                type="primary"
                :disabled="!activeConnId"
                :loading="executing"
                @click="runQuery()"
              >
                <template #icon><PlayCircleOutlined /></template>
                {{ $t("Run Query") }}
              </Button>
            </div>

            <div ref="sqlEditorContainer" class="dbm-sql-editor"></div>

            <div v-if="queryStatus" :class="['dbm-status', queryStatus.error ? 'error' : 'ok']">
              {{ queryStatus.text }}
            </div>

            <div v-if="resultColumns.length > 0" class="dbm-filter-bar">
              <Input
                v-model:value="rowFilter"
                :placeholder="$t('Filter rows...')"
                allowClear
                style="max-width: 280px"
              />
            </div>

            <Table
              v-if="resultColumns.length > 0"
              :dataSource="filteredRows"
              :columns="resultColumns"
              :pagination="{ pageSize: 25, showSizeChanger: true }"
              :scroll="{ x: 'max-content' }"
              size="small"
              bordered
            />
          </div>
        </div>
      </TabPane>

      <!-- TAB 2: DATABASES MANAGEMENT -->
      <TabPane key="databases" :tab="$t('Databases')">
        <div class="dbm-section-bar">
          <Button type="primary" :disabled="!activeConnId" @click="createDbModalOpen = true">
            <template #icon><PlusOutlined /></template>
            {{ $t("Create Database") }}
          </Button>
        </div>

        <Table
          :dataSource="databases.map((name) => ({ name }))"
          :columns="dbColumns"
          rowKey="name"
          size="small"
          :pagination="false"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'action'">
              <div class="dbm-actions">
                <Button size="small" @click="switchToDb(record.name)">
                  {{ $t("Browse Tables") }}
                </Button>
                <Button danger size="small" @click="dropDatabase(record.name)">
                  {{ $t("Drop") }}
                </Button>
              </div>
            </template>
          </template>
        </Table>
      </TabPane>

      <!-- TAB 3: USERS & PERMISSIONS -->
      <TabPane key="users" :tab="$t('Users & Permissions')">
        <div class="dbm-section-bar">
          <Button type="primary" :disabled="!activeConnId" @click="createUserModalOpen = true">
            <template #icon><UserAddOutlined /></template>
            {{ $t("Create User") }}
          </Button>
          <Button :disabled="!activeConnId" @click="openPermModal()">
            <template #icon><SafetyCertificateOutlined /></template>
            {{ $t("Assign Permission") }}
          </Button>
        </div>

        <Table
          :dataSource="users"
          :columns="userColumns"
          :rowKey="(r: any) => `${r.username}@${r.host}`"
          size="small"
          :pagination="false"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'action'">
              <div class="dbm-actions">
                <Button size="small" @click="openPermModal(record)">
                  {{ $t("Assign Permission") }}
                </Button>
                <Button danger size="small" @click="dropUser(record)">
                  {{ $t("Drop") }}
                </Button>
              </div>
            </template>
          </template>
        </Table>
      </TabPane>
    </Tabs>

    <!-- Modal 1: New Connection -->
    <Modal
      v-model:open="connModalOpen"
      :title="$t('Database Connection')"
      :confirmLoading="savingConn"
      @ok="saveConnection"
    >
      <div class="dbm-form-group">
        <label>{{ $t("Connection Name") }}</label>
        <Input v-model:value="connForm.name" placeholder="Local Server" />
      </div>

      <div class="dbm-form-group">
        <label>{{ $t("Driver") }}</label>
        <Select v-model:value="connForm.driver" style="width: 100%">
          <SelectOption value="mysql">MySQL / MariaDB</SelectOption>
          <SelectOption value="postgres">PostgreSQL</SelectOption>
          <SelectOption value="sqlite">SQLite</SelectOption>
        </Select>
      </div>

      <template v-if="connForm.driver !== 'sqlite'">
        <div class="dbm-form-row">
          <div class="dbm-form-group" style="flex: 3">
            <label>{{ $t("Host") }}</label>
            <Input v-model:value="connForm.host" placeholder="127.0.0.1" />
          </div>
          <div class="dbm-form-group" style="flex: 1">
            <label>{{ $t("Port") }}</label>
            <Input
              v-model:value="connForm.port"
              :placeholder="connForm.driver === 'postgres' ? '5432' : '3306'"
            />
          </div>
        </div>

        <div class="dbm-form-row">
          <div class="dbm-form-group" style="flex: 1">
            <label>{{ $t("Username") }}</label>
            <Input v-model:value="connForm.user" placeholder="root" />
          </div>
          <div class="dbm-form-group" style="flex: 1">
            <label>{{ $t("Password") }}</label>
            <InputPassword
              v-model:value="connForm.password"
              :placeholder="
                hasDefaultPassword ? $t('Leave blank to use Default Root Password') : ''
              "
            />
          </div>
        </div>
      </template>

      <div class="dbm-form-group">
        <label>
          {{
            connForm.driver === "sqlite"
              ? $t("Relative SQLite File Path")
              : $t("Default Database (Optional)")
          }}
        </label>
        <Input
          v-model:value="connForm.database"
          :placeholder="connForm.driver === 'sqlite' ? 'app/database.sqlite' : 'mysql'"
        />
      </div>

      <Button :loading="testingConn" @click="testConnection">
        {{ $t("Test Connection") }}
      </Button>
    </Modal>

    <!-- Modal 2: Create Database -->
    <Modal v-model:open="createDbModalOpen" :title="$t('Create Database')" @ok="createDatabase">
      <div class="dbm-form-group">
        <label>{{ $t("Database Name") }}</label>
        <Input v-model:value="newDbForm.name" placeholder="app_production" />
      </div>
      <div class="dbm-form-group">
        <label>{{ $t("Charset (MySQL)") }}</label>
        <Input v-model:value="newDbForm.charset" placeholder="utf8mb4" />
      </div>
    </Modal>

    <!-- Modal 3: Create User -->
    <Modal v-model:open="createUserModalOpen" :title="$t('Create Database User')" @ok="createUser">
      <div class="dbm-form-group">
        <label>{{ $t("Username") }}</label>
        <Input v-model:value="newUserForm.username" placeholder="app_user" />
      </div>
      <div class="dbm-form-group">
        <label>{{ $t("Host (MySQL)") }}</label>
        <Input v-model:value="newUserForm.host" placeholder="%" />
      </div>
      <div class="dbm-form-group">
        <label>{{ $t("Password") }}</label>
        <InputPassword v-model:value="newUserForm.password" />
      </div>
    </Modal>

    <!-- Modal 4: Assign / Revoke Permission -->
    <Modal
      v-model:open="permModalOpen"
      :title="$t('Manage User Database Permission')"
      @ok="submitPermission"
    >
      <div class="dbm-form-group">
        <label>{{ $t("Action") }}</label>
        <Select v-model:value="permForm.action" style="width: 100%">
          <SelectOption value="grant">{{ $t("Grant Permission") }}</SelectOption>
          <SelectOption value="revoke">{{ $t("Revoke Permission") }}</SelectOption>
        </Select>
      </div>
      <div class="dbm-form-group">
        <label>{{ $t("User") }}</label>
        <Select v-model:value="permForm.userKey" style="width: 100%">
          <SelectOption
            v-for="u in users"
            :key="`${u.username}@${u.host}`"
            :value="`${u.username}@${u.host}`"
          >
            {{ u.username }}@{{ u.host }}
          </SelectOption>
        </Select>
      </div>
      <div class="dbm-form-group">
        <label>{{ $t("Target Database") }}</label>
        <Select v-model:value="permForm.database" style="width: 100%">
          <SelectOption v-for="db in databases" :key="db" :value="db">
            {{ db }}
          </SelectOption>
        </Select>
      </div>
      <div class="dbm-form-group">
        <label>{{ $t("Privilege Level") }}</label>
        <Select v-model:value="permForm.privileges" style="width: 100%">
          <SelectOption value="ALL PRIVILEGES">ALL PRIVILEGES</SelectOption>
          <SelectOption value="READ_WRITE"
            >READ & WRITE (SELECT, INSERT, UPDATE, DELETE, ALTER)</SelectOption
          >
          <SelectOption value="READ_ONLY">READ ONLY (SELECT)</SelectOption>
        </Select>
      </div>
    </Modal>
  </div>
</template>

<script setup lang="ts">
import { useShared } from "@nginxui/plugin-sdk";
import { EditorState } from "@codemirror/state";
import { EditorView, keymap } from "@codemirror/view";
import { basicSetup } from "codemirror";
import { sql } from "@codemirror/lang-sql";
import { oneDark } from "@codemirror/theme-one-dark";

const API_BASE = "/plugins/io.github.aurakomputer.databasemanager/http";

const { Button, Table, Modal, Input, InputPassword, Select, SelectOption, Tabs, TabPane, message } =
  window.NginxUI.shared.antdvNext;

const {
  PlusOutlined,
  ReloadOutlined,
  DeleteOutlined,
  TableOutlined,
  PlayCircleOutlined,
  UserAddOutlined,
  SafetyCertificateOutlined,
} = window.NginxUI.shared.antdvIcons;

const { ref, reactive, computed, onMounted, onBeforeUnmount } = window.NginxUI.shared.vue;

const shared = useShared();
const http = shared.http;
const $t = (msgid: string) => (shared.gettext as any).$gettext(msgid);

const activeTab = ref("query");
const connections = ref<any[]>([]);
const activeConnId = ref<string | undefined>(undefined);
const activeDatabase = ref<string | undefined>(undefined);
const hasDefaultPassword = ref(false);

const databases = ref<string[]>([]);
const users = ref<any[]>([]);
const tables = ref<string[]>([]);
const selectedTable = ref("");
const loadingTables = ref(false);

// Modals & Forms
const connModalOpen = ref(false);
const savingConn = ref(false);
const testingConn = ref(false);
const connForm = reactive({
  id: "",
  name: "",
  driver: "mysql",
  host: "127.0.0.1",
  port: "3306",
  user: "root",
  password: "",
  database: "",
});

const createDbModalOpen = ref(false);
const newDbForm = reactive({ name: "", charset: "utf8mb4" });

const createUserModalOpen = ref(false);
const newUserForm = reactive({ username: "", host: "%", password: "" });

const permModalOpen = ref(false);
const permForm = reactive({
  action: "grant",
  userKey: "",
  database: "",
  privileges: "ALL PRIVILEGES",
});

// Query Editor & Simple Data Grid
const sqlEditorContainer = ref<HTMLElement | null>(null);
let editorView: EditorView | null = null;
const executing = ref(false);
const queryStatus = ref<{ text: string; error: boolean } | null>(null);
const resultColumns = ref<any[]>([]);
const resultRows = ref<Record<string, any>[]>([]);
const rowFilter = ref("");

const dbColumns = [
  { title: $t("Database Name"), dataIndex: "name", key: "name" },
  { title: $t("Actions"), key: "action", width: 220 },
];

const userColumns = [
  { title: $t("Username"), dataIndex: "username", key: "username" },
  { title: $t("Host"), dataIndex: "host", key: "host", width: 160 },
  { title: $t("Actions"), key: "action", width: 240 },
];

const filteredRows = computed(() => {
  const q = rowFilter.value.trim().toLowerCase();
  if (!q) return resultRows.value;
  return resultRows.value.filter((row) =>
    Object.values(row).some((val) =>
      String(val ?? "")
        .toLowerCase()
        .includes(q),
    ),
  );
});

function getErrorMsg(err: any): string {
  return err?.response?.data?.error || err?.message || "Operation failed";
}

function unwrap(res: any) {
  return res?.data !== undefined ? res.data : res;
}

async function loadConnections() {
  try {
    const data = unwrap(await http.get<any>(`${API_BASE}/connections`));
    connections.value = data.connections || [];
    hasDefaultPassword.value = Boolean(data.config?.has_default_password);
    if (data.config?.default_driver) {
      connForm.driver = data.config.default_driver;
    }
    if (!activeConnId.value && connections.value.length > 0) {
      activeConnId.value = connections.value[0].id;
      activeDatabase.value = connections.value[0].database || undefined;
      await refreshAll();
    }
  } catch (err) {
    message?.error(getErrorMsg(err));
  }
}

async function onConnectionChange() {
  const conn = connections.value.find((c) => c.id === activeConnId.value);
  activeDatabase.value = conn?.database || undefined;
  selectedTable.value = "";
  resultColumns.value = [];
  resultRows.value = [];
  queryStatus.value = null;
  await refreshAll();
}

async function onDatabaseChange() {
  selectedTable.value = "";
  await loadTables();
}

async function refreshAll() {
  if (!activeConnId.value) return;
  await Promise.all([loadDatabases(), loadUsers(), loadTables()]);
}

async function loadDatabases() {
  try {
    const data = unwrap(
      await http.get<any>(`${API_BASE}/databases`, {
        params: { connection_id: activeConnId.value },
      }),
    );
    databases.value = data.databases || [];
    if (!activeDatabase.value && databases.value.length > 0) {
      activeDatabase.value = databases.value[0];
    }
  } catch {
    databases.value = [];
  }
}

async function loadUsers() {
  try {
    const data = unwrap(
      await http.get<any>(`${API_BASE}/users`, {
        params: { connection_id: activeConnId.value },
      }),
    );
    users.value = data.users || [];
  } catch {
    users.value = [];
  }
}

async function loadTables() {
  if (!activeConnId.value) return;
  loadingTables.value = true;
  try {
    const data = unwrap(
      await http.get<any>(`${API_BASE}/tables`, {
        params: {
          connection_id: activeConnId.value,
          database: activeDatabase.value || "",
        },
      }),
    );
    tables.value = data.tables || [];
  } catch (err) {
    message?.error(getErrorMsg(err));
  } finally {
    loadingTables.value = false;
  }
}

function selectTable(tbl: string) {
  selectedTable.value = tbl;
  const query = `SELECT * FROM ${tbl} LIMIT 100;`;
  if (editorView) {
    editorView.dispatch({
      changes: { from: 0, to: editorView.state.doc.length, insert: query },
    });
  }
  runQuery(query);
}

async function runQuery(overrideSql?: string) {
  if (!activeConnId.value) return;
  const queryText = overrideSql ?? editorView?.state.doc.toString() ?? "";
  if (!queryText.trim()) return;

  executing.value = true;
  queryStatus.value = null;
  rowFilter.value = "";
  try {
    const data = unwrap(
      await http.post<any>(`${API_BASE}/query`, {
        connection_id: activeConnId.value,
        database: activeDatabase.value || "",
        sql: queryText,
      }),
    );

    if (data.type === "select") {
      const cols: string[] = data.columns || [];
      resultColumns.value = cols.map((col) => ({
        title: col,
        dataIndex: col,
        key: col,
        ellipsis: true,
      }));
      resultRows.value = (data.rows || []).map((row: any, idx: number) => ({
        key: idx,
        ...row,
      }));
      queryStatus.value = {
        text: `Returned ${resultRows.value.length} row(s) in ${data.duration_ms} ms`,
        error: false,
      };
    } else {
      resultColumns.value = [];
      resultRows.value = [];
      queryStatus.value = {
        text: `Query executed. Rows affected: ${data.rows_affected} (${data.duration_ms} ms)`,
        error: false,
      };
      await refreshAll();
    }
  } catch (err) {
    resultColumns.value = [];
    resultRows.value = [];
    queryStatus.value = { text: getErrorMsg(err), error: true };
  } finally {
    executing.value = false;
  }
}

// Connection CRUD
function openConnModal() {
  connForm.id = "";
  connForm.name = "";
  connForm.host = "127.0.0.1";
  connForm.port = connForm.driver === "postgres" ? "5432" : "3306";
  connForm.user = connForm.driver === "postgres" ? "postgres" : "root";
  connForm.password = "";
  connForm.database = "";
  connModalOpen.value = true;
}

async function testConnection() {
  testingConn.value = true;
  try {
    await http.post(`${API_BASE}/connections/test`, {
      ...connForm,
      port: Number(connForm.port) || 0,
    });
    message?.success($t("Connection successful"));
  } catch (err) {
    message?.error(getErrorMsg(err));
  } finally {
    testingConn.value = false;
  }
}

async function saveConnection() {
  savingConn.value = true;
  try {
    const data = unwrap(
      await http.post<any>(`${API_BASE}/connections`, {
        ...connForm,
        port: Number(connForm.port) || 0,
      }),
    );
    message?.success($t("Connection saved"));
    connModalOpen.value = false;
    await loadConnections();
    if (data.id) {
      activeConnId.value = data.id;
      await onConnectionChange();
    }
  } catch (err) {
    message?.error(getErrorMsg(err));
  } finally {
    savingConn.value = false;
  }
}

async function deleteConnection(id: string) {
  try {
    await http.delete(`${API_BASE}/connections`, { params: { id } });
    message?.success($t("Connection deleted"));
    activeConnId.value = undefined;
    databases.value = [];
    users.value = [];
    tables.value = [];
    await loadConnections();
  } catch (err) {
    message?.error(getErrorMsg(err));
  }
}

// Database Management
async function createDatabase() {
  if (!newDbForm.name.trim()) return;
  try {
    await http.post(`${API_BASE}/databases`, {
      connection_id: activeConnId.value,
      name: newDbForm.name.trim(),
      charset: newDbForm.charset.trim() || "utf8mb4",
    });
    message?.success($t("Database created"));
    createDbModalOpen.value = false;
    newDbForm.name = "";
    await loadDatabases();
  } catch (err) {
    message?.error(getErrorMsg(err));
  }
}

async function dropDatabase(name: string) {
  try {
    await http.delete(`${API_BASE}/databases`, {
      params: { connection_id: activeConnId.value, name },
    });
    message?.success($t("Database dropped"));
    if (activeDatabase.value === name) {
      activeDatabase.value = undefined;
    }
    await loadDatabases();
  } catch (err) {
    message?.error(getErrorMsg(err));
  }
}

function switchToDb(name: string) {
  activeDatabase.value = name;
  activeTab.value = "query";
  loadTables();
}

// User & Permission Management
async function createUser() {
  if (!newUserForm.username.trim() || !newUserForm.password) return;
  try {
    await http.post(`${API_BASE}/users`, {
      connection_id: activeConnId.value,
      username: newUserForm.username.trim(),
      host: newUserForm.host.trim() || "%",
      password: newUserForm.password,
    });
    message?.success($t("User created"));
    createUserModalOpen.value = false;
    newUserForm.username = "";
    newUserForm.password = "";
    await loadUsers();
  } catch (err) {
    message?.error(getErrorMsg(err));
  }
}

async function dropUser(user: { username: string; host: string }) {
  try {
    await http.delete(`${API_BASE}/users`, {
      params: {
        connection_id: activeConnId.value,
        username: user.username,
        host: user.host,
      },
    });
    message?.success($t("User dropped"));
    await loadUsers();
  } catch (err) {
    message?.error(getErrorMsg(err));
  }
}

function openPermModal(user?: { username: string; host: string }) {
  permForm.action = "grant";
  permForm.userKey = user
    ? `${user.username}@${user.host}`
    : users.value[0]
      ? `${users.value[0].username}@${users.value[0].host}`
      : "";
  permForm.database = activeDatabase.value || databases.value[0] || "";
  permForm.privileges = "ALL PRIVILEGES";
  permModalOpen.value = true;
}

async function submitPermission() {
  if (!permForm.userKey || !permForm.database) return;
  const [username, host] = permForm.userKey.split("@");
  try {
    await http.post(`${API_BASE}/permissions`, {
      connection_id: activeConnId.value,
      action: permForm.action,
      username,
      host: host || "%",
      database: permForm.database,
      privileges: permForm.privileges,
    });
    message?.success($t("Permissions updated"));
    permModalOpen.value = false;
  } catch (err) {
    message?.error(getErrorMsg(err));
  }
}

onMounted(() => {
  loadConnections();

  if (sqlEditorContainer.value) {
    const runShortcut = keymap.of([
      {
        key: "Mod-Enter",
        run: () => {
          runQuery();
          return true;
        },
      },
    ]);

    editorView = new EditorView({
      state: EditorState.create({
        doc: "SELECT 1;",
        extensions: [runShortcut, basicSetup, sql(), oneDark],
      }),
      parent: sqlEditorContainer.value,
    });
  }
});

onBeforeUnmount(() => {
  editorView?.destroy();
});
</script>

<style scoped>
.dbm-container {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.dbm-toolbar,
.dbm-section-bar {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
  margin-bottom: 10px;
}
.dbm-workspace {
  display: flex;
  gap: 12px;
  min-height: 500px;
}
.dbm-sidebar {
  width: 230px;
  flex-shrink: 0;
  border: 1px solid var(--ant-color-border);
  border-radius: 6px;
  overflow: hidden;
  display: flex;
  flex-direction: column;
}
.dbm-sidebar-header {
  padding: 10px 12px;
  font-weight: 600;
  border-bottom: 1px solid var(--ant-color-border);
  background: var(--ant-color-fill-alter);
}
.dbm-table-list {
  list-style: none;
  margin: 0;
  padding: 4px;
  overflow-y: auto;
  max-height: 460px;
}
.dbm-table-item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 10px;
  border-radius: 4px;
  cursor: pointer;
}
.dbm-table-item:hover {
  background: var(--ant-color-fill-secondary);
}
.dbm-table-item.active {
  background: var(--ant-color-primary-bg);
  color: var(--ant-color-primary);
  font-weight: 500;
}
.dbm-empty {
  padding: 16px;
  text-align: center;
  color: var(--ant-color-text-secondary);
}
.dbm-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.dbm-editor-bar {
  display: flex;
  justify-content: space-between;
  align-items: center;
}
.dbm-filter-bar {
  display: flex;
  justify-content: flex-end;
}
.dbm-hint {
  font-size: 12px;
  color: var(--ant-color-text-secondary);
}
.dbm-sql-editor {
  border: 1px solid var(--ant-color-border);
  border-radius: 6px;
  overflow: hidden;
}
.dbm-sql-editor :deep(.cm-editor) {
  min-height: 130px;
  max-height: 240px;
}
.dbm-status {
  padding: 8px 12px;
  border-radius: 6px;
  font-size: 13px;
}
.dbm-status.ok {
  background: var(--ant-color-success-bg);
  border: 1px solid var(--ant-color-success-border);
}
.dbm-status.error {
  background: var(--ant-color-error-bg);
  border: 1px solid var(--ant-color-error-border);
  color: var(--ant-color-error);
}
.dbm-actions {
  display: flex;
  gap: 6px;
}
.dbm-form-group {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-bottom: 12px;
}
.dbm-form-row {
  display: flex;
  gap: 12px;
}
</style>
