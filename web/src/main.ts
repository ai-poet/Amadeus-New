import { createApp } from 'vue';
import { createPinia } from 'pinia';
import 'katex/dist/katex.min.css';
import '@/app/styles/fonts.css';
import '@/app/styles/tokens.css';
import '@/app/styles/layout.css';
import App from './App.vue';
import { router, setupRouter } from './router';
import { reportError } from '@/app/platform/feedback';
import { configureHttp } from '@/app/platform/http';
import { initializeStorage } from '@/app/platform/storage';
import { stageBus } from '@/app/stage/bus';
import { registerAllTools } from '@/app/services/mcp/registerTools';
import { hydrateLocalMemory } from '@/app/services/memory/localMemory';
import { pruneSessionLog } from '@/app/services/memory/sessionLog';
import { hydrateUserPersona } from '@/app/services/userPersona';
import { useAmAuthStore } from '@/app/stores/auth';
import { useAmChatStore } from '@/app/stores/chat';
import { useAmPermissionStore } from '@/app/stores/permissions';

async function bootstrap() {
  document.documentElement.setAttribute('data-am-app', '');
  await initializeStorage();
  stageBus.hydrate();
  await hydrateLocalMemory()
  await hydrateUserPersona()

  const app = createApp(App);
  const pinia = createPinia();
  app.use(pinia);

  const amAuth = useAmAuthStore(pinia);
  configureHttp({
    onUnauthorized: () => {
      const chat = useAmChatStore(pinia);
      chat.messages = [];
      void chat.disconnect();
      amAuth.logout();
      void router.replace({ name: 'login' });
    },
    reportError,
  });

  // Bind permissions and register MCP tools before initial navigation can open WebSocket.
  useAmPermissionStore(pinia).bind();
  registerAllTools();

  await setupRouter(app);
  app.mount('#app');

  void amAuth.refreshIfNeeded();
  void pruneSessionLog();
}

void bootstrap();
