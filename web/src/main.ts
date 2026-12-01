import { createApp } from 'vue'
import { createRouter, createWebHistory } from 'vue-router'
import App from './App.vue'
import WorkspaceShell from './WorkspaceShell.vue'
import ConversationWorkspace from './ConversationWorkspace.vue'
import OverviewPage from './pages/OverviewPage.vue'
import InventoryPage from './pages/InventoryPage.vue'
import AuditsPage from './pages/AuditsPage.vue'
import FindingsPage from './pages/FindingsPage.vue'
import ReportsPage from './pages/ReportsPage.vue'
import './style.css'
import './workspace.css'

const router = createRouter({
  history: createWebHistory(),
  scrollBehavior(to, from, savedPosition) {
    if (savedPosition) return savedPosition
    if (to.hash) return { el: to.hash, top: 16 }
    if (to.path !== from.path) return { top: 0 }
  },
  routes: [
    { path: '/', redirect: '/conversations' },
    { path: '/', component: WorkspaceShell, children: [
      { path: 'conversations', name: 'conversations', component: ConversationWorkspace },
      { path: 'overview', name: 'overview', component: OverviewPage },
      { path: 'inventory/:id?', name: 'inventory', component: InventoryPage },
      { path: 'audits/:id?', name: 'audits', component: AuditsPage },
      { path: 'findings', name: 'findings', component: FindingsPage },
      { path: 'reports/:id?', name: 'reports', component: ReportsPage },
    ] },
    { path: '/:pathMatch(.*)*', redirect: '/conversations' },
  ],
})

createApp(App).use(router).mount('#app')
