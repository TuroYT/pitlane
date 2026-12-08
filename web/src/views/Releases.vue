<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { api, ago, post, live, targetName, type ReleaseBump, type ReleaseConfig, type ReleaseView } from '../api'
import { can } from '../session'
import { fromRows, levelLabel, safeUrl, toRows, type TypeRow } from '../releases'
import Icon from '../components/Icon.vue'

const isAdmin = computed(() => can('admin'))
const repos = computed(() => (live.snap?.targets ?? []).filter((t) => t.kind === 'repo'))

const selected = ref<number | null>(null)
const view = ref<ReleaseView | null>(null)
const loading = ref(false)
const busy = ref('')
const error = ref('')
const notice = ref('')

async function load() {
  if (selected.value === null) return
  const id = selected.value
  loading.value = true
  error.value = ''
  try {
    const v = await api<ReleaseView>(`/api/releases/${id}`)
    if (id !== selected.value) return // another repository was picked meanwhile
    view.value = v
    resetForm(v.config)
  } catch (e) {
    if (id !== selected.value) return
    view.value = null
    error.value = (e as Error).message
  } finally {
    if (id === selected.value) loading.value = false
  }
}

// The first repository is picked once the live state has the list.
watch(repos, (list) => {
  if (selected.value === null && list.length) selected.value = list[0].id
}, { immediate: true })
watch(selected, () => {
  notice.value = ''
  view.value = null
  void load()
})
onMounted(load)

async function act(what: 'pr' | 'publish') {
  if (selected.value === null || !view.value) return
  if (what === 'publish' && !confirm(`Publish ${view.value.publish?.tag} on GitHub? This creates the tag and the release.`)) return
  busy.value = what
  error.value = notice.value = ''
  try {
    if (what === 'pr') {
      view.value = await post<ReleaseView>(`/api/releases/${selected.value}/pr`, {})
      notice.value = 'The release pull request is up to date.'
    } else {
      const r = await post<{ tag: string }>(`/api/releases/${selected.value}/publish`, {})
      notice.value = `Published ${r.tag}.`
      await load()
    }
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = ''
  }
}

// --- configuration (admins)

const form = ref<ReleaseConfig | null>(null)
const rows = ref<TypeRow[]>([])
const saving = ref(false)

function resetForm(c: ReleaseConfig) {
  form.value = { ...c }
  rows.value = toRows(c)
}

function addRow() {
  rows.value.push({ type: '', title: '', hidden: false, bump: 'none' })
}

async function saveConfig() {
  if (selected.value === null || !form.value) return
  saving.value = true
  error.value = notice.value = ''
  try {
    await post(`/api/releases/${selected.value}/config`, { ...form.value, ...fromRows(rows.value) }, 'PUT')
    notice.value = 'Configuration saved.'
    await load()
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    saving.value = false
  }
}

const bumps: ReleaseBump[] = ['none', 'patch', 'minor', 'major']
const prOutdated = computed(() => !!view.value?.pr?.version && !!view.value.next && view.value.pr.version !== view.value.next.version)
const canPR = computed(() => !!view.value?.next && !view.value.publish && !view.value.problem)
const gitHubDoc = 'https://github.com/TuroYT/pitlane/blob/main/docs/releases.md'
</script>

<template>
  <div class="stack-lg">
    <div class="page-head">
      <div class="row-between">
        <h1>Releases</h1>
        <button type="button" class="small" :disabled="loading || selected === null" @click="load">{{ loading ? 'Loading…' : 'Refresh' }}</button>
      </div>
      <p class="muted">
        Next version and changelog of a repository, worked out from its
        <a href="https://www.conventionalcommits.org" target="_blank" rel="noopener">Conventional Commits</a> since the last release.
        Admins can open the release pull request, then publish the release once it is merged.
        <a :href="gitHubDoc" target="_blank" rel="noopener">How it works</a>
      </p>
    </div>
    <p v-if="error" class="alert error" role="alert">{{ error }}</p>
    <p v-if="notice" class="alert info" role="status">{{ notice }}</p>

    <p v-if="!repos.length" class="empty">No repository uses Pitlane yet. Enable one in Repositories first.</p>
    <template v-else>
      <label class="repo-pick">
        Repository
        <select v-model="selected">
          <option v-for="t in repos" :key="t.id" :value="t.id">{{ targetName(t) }}</option>
        </select>
      </label>

      <p v-if="loading && !view" class="muted" role="status">Reading {{ targetName(repos.find((t) => t.id === selected) ?? repos[0]) }} on GitHub…</p>

      <template v-if="view">
        <p v-if="view.problem" class="alert error" role="alert">{{ view.problem }}</p>

        <section class="card stack">
          <div class="rel-grid">
            <div>
              <div class="muted small">Last release</div>
              <strong v-if="view.current">
                <a v-if="safeUrl(view.current.url)" :href="safeUrl(view.current.url)" target="_blank" rel="noopener">{{ view.current.tag }}</a>
                <template v-else>{{ view.current.tag }}</template>
              </strong>
              <strong v-else class="muted">none yet</strong>
              <div v-if="view.current?.publishedAt" class="muted small">{{ ago(view.current.publishedAt) }} ago</div>
            </div>
            <div>
              <div class="muted small">Next release</div>
              <template v-if="view.next">
                <strong>{{ view.next.tag }}</strong>
                <span class="badge muted">{{ levelLabel[view.next.level] ?? view.next.level }}</span>
              </template>
              <strong v-else class="muted">nothing to release</strong>
              <div class="muted small">on {{ view.branch }}</div>
            </div>
            <div>
              <div class="muted small">Release pull request</div>
              <template v-if="view.pr">
                <a v-if="safeUrl(view.pr.url)" :href="safeUrl(view.pr.url)" target="_blank" rel="noopener"><Icon name="pr" /> #{{ view.pr.number }}</a>
                <span v-else>#{{ view.pr.number }}</span>
                <span v-if="prOutdated" class="badge warn" title="New commits changed the next version: update the pull request">outdated</span>
              </template>
              <span v-else class="muted">none open</span>
            </div>
          </div>

          <p v-if="view.truncated" class="alert info">
            Only the first 500 commits since the last release are read: the next version may be higher than shown.
          </p>

          <div v-if="view.publish" class="alert info">
            <strong>{{ view.publish.tag }}</strong> was merged
            (<a v-if="safeUrl(view.publish.prUrl)" :href="safeUrl(view.publish.prUrl)" target="_blank" rel="noopener">#{{ view.publish.pr }}</a><template v-else>#{{ view.publish.pr }}</template>)
            and is not published yet.
            <button v-if="isAdmin" type="button" class="primary small" :disabled="!!busy" @click="act('publish')">
              {{ busy === 'publish' ? 'Publishing…' : `Publish ${view.publish.tag}` }}
            </button>
          </div>
          <div v-else-if="isAdmin" class="filters">
            <button type="button" class="primary" :disabled="!canPR || !!busy" @click="act('pr')">
              {{ busy === 'pr' ? 'Working…' : view.pr ? 'Update the release pull request' : 'Open the release pull request' }}
            </button>
            <span v-if="!view.next && !view.problem" class="muted small">No commit since the last release asks for one.</span>
          </div>
          <p v-else class="muted small">Your role is read only: an admin opens and publishes releases.</p>
        </section>

        <section>
          <div class="section-head"><h2>Commits since the last release</h2></div>
          <div class="table-wrap">
            <table class="table">
              <thead><tr><th>Commit</th><th>Type</th><th>Message</th><th title="What the commit does to the version">Bump</th><th title="Shown in the changelog">Changelog</th></tr></thead>
              <tbody>
                <tr v-if="!view.commits.length"><td colspan="5" class="empty">No commit since the last release.</td></tr>
                <tr v-for="c in view.commits" :key="c.sha">
                  <td>
                    <a v-if="safeUrl(c.url)" :href="safeUrl(c.url)" target="_blank" rel="noopener"><code>{{ c.sha.slice(0, 7) }}</code></a>
                    <code v-else>{{ c.sha.slice(0, 7) }}</code>
                  </td>
                  <td><span v-if="c.type" class="badge muted">{{ c.type }}{{ c.scope ? `(${c.scope})` : '' }}</span><span v-else class="muted small" title="Not a Conventional Commit">other</span></td>
                  <td>{{ c.description || '—' }}<span v-if="c.breaking" class="badge warn" :title="c.breakingNote">breaking</span></td>
                  <td><span :class="{ muted: c.effect === 'none' }">{{ c.effect }}</span></td>
                  <td><Icon v-if="c.inChangelog" name="check" label="In the changelog" /><span v-else class="muted">—</span></td>
                </tr>
              </tbody>
            </table>
          </div>
        </section>

        <section v-if="view.changelog">
          <div class="section-head"><h2>Changelog preview</h2></div>
          <pre class="code">{{ view.changelog }}</pre>
        </section>

        <form v-if="isAdmin && form" class="card stack" @submit.prevent="saveConfig">
          <h2>Configuration</h2>
          <p class="muted small">Saved per repository. Nothing is written to the repository: the rules live in Pitlane.</p>
          <div class="grid2">
            <label>Tag template<input v-model="form.tagTemplate" required /><small>Must hold {version}, e.g. v{version}.</small></label>
            <label>First version<input v-model="form.initialVersion" required /><small>Used when the repository has no release.</small></label>
            <label>Released branch<input v-model="form.branch" placeholder="default branch" /></label>
            <label>Release branch<input v-model="form.releaseBranch" required /><small>Pitlane rebuilds it on each update: do not push there.</small></label>
            <label>Changelog file<input v-model="form.changelogPath" placeholder="none" /><small>Updated by the release pull request.</small></label>
            <label>Version file<input v-model="form.versionFile" placeholder="none" /><small>A text file holding only the version.</small></label>
          </div>
          <label>Pull request title<input v-model="form.prTitle" required /><small>{version} and {tag} are replaced.</small></label>
          <label class="inline"><input v-model="form.preMajor" type="checkbox" /><span>While the major version is 0, a breaking change bumps the minor version</span></label>

          <div class="table-wrap">
            <table class="table">
              <thead><tr><th>Commit type</th><th>Changelog section</th><th>Hidden</th><th>Bump</th><th></th></tr></thead>
              <tbody>
                <tr v-for="(r, i) in rows" :key="i">
                  <td><input v-model="r.type" aria-label="Commit type" class="num wide" /></td>
                  <td><input v-model="r.title" aria-label="Section title" placeholder="not in the changelog" /></td>
                  <td><input v-model="r.hidden" type="checkbox" aria-label="Hidden section" :disabled="!r.title" /></td>
                  <td>
                    <select v-model="r.bump" aria-label="Bump">
                      <option v-for="b in bumps" :key="b" :value="b">{{ b }}</option>
                    </select>
                  </td>
                  <td><button type="button" class="small" @click="rows.splice(i, 1)">Remove</button></td>
                </tr>
              </tbody>
            </table>
          </div>
          <div class="filters">
            <button type="button" class="small" @click="addRow">Add a type</button>
            <button type="submit" class="primary" :disabled="saving">{{ saving ? 'Saving…' : 'Save configuration' }}</button>
          </div>
        </form>
      </template>
    </template>
  </div>
</template>

<style scoped>
.repo-pick { max-width: 360px; }
.rel-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(180px, 1fr)); gap: 16px; }
.wide { width: 9em; }
</style>
