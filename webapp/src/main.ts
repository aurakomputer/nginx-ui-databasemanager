import { defineNginxUIPlugin, registerPlugin } from "@nginxui/plugin-sdk";
import DatabaseManager from "./databasemanager.vue";

registerPlugin(
  "io.github.aurakomputer.databasemanager",
  defineNginxUIPlugin({
    setup(registry) {
      registry.registerRoute({
        path: "databasemanager",
        name: "DatabaseManager",
        component: DatabaseManager,
        meta: { title: "Database Manager" },
      });
    },
    teardown() {},
  }),
);
