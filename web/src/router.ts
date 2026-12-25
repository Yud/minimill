import { createRouter, createWebHistory } from 'vue-router'
import AgentEditorView from './views/AgentEditorView.vue'
import AgentsView from './views/AgentsView.vue'
import ConnectorsView from './views/ConnectorsView.vue'
import ProjectsView from './views/ProjectsView.vue'
import ConnectorView from './views/ConnectorView.vue'
import HomeView from './views/HomeView.vue'
import RunView from './views/RunView.vue'
import RunsView from './views/RunsView.vue'
import SettingsView from './views/SettingsView.vue'
import SetupView from './views/SetupView.vue'
import StartRunView from './views/StartRunView.vue'
import WorkflowEditorView from './views/WorkflowEditorView.vue'
import WorkflowsView from './views/WorkflowsView.vue'

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', component: HomeView },
    { path: '/start', component: StartRunView },
    { path: '/runs', component: RunsView },
    { path: '/runs/:id', component: RunView, props: true },
    { path: '/workflows', component: WorkflowsView },
    { path: '/workflows/new', component: WorkflowEditorView },
    { path: '/workflows/edit', component: WorkflowEditorView },
    { path: '/agents', component: AgentsView },
    { path: '/agents/new', component: AgentEditorView },
    { path: '/agents/edit', component: AgentEditorView },
    { path: '/projects', component: ProjectsView },
    { path: '/connectors', component: ConnectorsView },
    { path: '/connectors/:name', component: ConnectorView, props: true },
    { path: '/settings', component: SettingsView },
    { path: '/setup', component: SetupView },
    { path: '/:rest(.*)', redirect: '/' },
  ],
})
