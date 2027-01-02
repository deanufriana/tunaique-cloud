<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Check, Pencil, Plus, Ruler, Tags, Trash2, X } from "@lucide/vue";
import Alert from "@/components/ui/Alert.vue";
import Button from "@/components/ui/Button.vue";
import { Card } from "@/components/ui/card";
import EmptyState from "@/components/ui/EmptyState.vue";
import Input from "@/components/ui/Input.vue";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { ApiError } from "@/lib/api";
import type { CategoryDTO, Envelope, UnitDTO } from "@/lib/types";
import { useAuthStore } from "@/stores/auth";
import { useToastStore } from "@/stores/toast";

const props = defineProps<{
  tab: "categories" | "units";
}>();

const emit = defineEmits<{
  changed: [];
}>();

const { t } = useI18n();
const auth = useAuthStore();
const toast = useToastStore();

const categories = ref<CategoryDTO[]>([]);
const units = ref<UnitDTO[]>([]);
const loading = ref(false);
const error = ref("");

const canWrite = computed(() => auth.hasMinRole("admin"));

const creating = ref(false);
const editingId = ref<string | null>(null);
const draftName = ref("");
const suggestions = ref<string[]>([]);
let suggestTimer: ReturnType<typeof setTimeout> | null = null;
const saving = ref(false);
const confirmDeleteId = ref<string | null>(null);
const deleting = ref(false);

const items = computed(() => (props.tab === "categories" ? categories.value : units.value));

const filteredSuggestions = computed(() => {
  const existing = new Set(items.value.map((i) => i.name.trim().toLowerCase()));
  return suggestions.value.filter((name) => !existing.has(name.trim().toLowerCase()));
});

async function fetchSuggestions(query: string) {
  if (!creating.value) {
    suggestions.value = [];
    return;
  }
  const base = props.tab === "categories" ? "/categories" : "/units";
  const q = query.trim();
  const url = q
    ? `${base}/suggestions?q=${encodeURIComponent(q)}&limit=10`
    : `${base}/suggestions?limit=10`;
  try {
    const res = await auth.api<{ data: string[] }>(url);
    suggestions.value = res.data ?? [];
  } catch {
    suggestions.value = [];
  }
}

function scheduleSuggestions(query: string) {
  if (suggestTimer) clearTimeout(suggestTimer);
  suggestTimer = setTimeout(() => {
    void fetchSuggestions(query);
  }, 180);
}

function pickSuggestion(name: string) {
  draftName.value = name;
  void saveItem();
}

async function loadData() {
  loading.value = true;
  error.value = "";
  try {
    const [catRes, unitRes] = await Promise.all([
      auth.api<Envelope<CategoryDTO>>("/categories"),
      auth.api<Envelope<UnitDTO>>("/units"),
    ]);
    categories.value = catRes.data ?? [];
    units.value = unitRes.data ?? [];
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : t("owner.catalogue.loadError");
  } finally {
    loading.value = false;
  }
}

function cancelInline() {
  creating.value = false;
  editingId.value = null;
  draftName.value = "";
  suggestions.value = [];
  if (suggestTimer) clearTimeout(suggestTimer);
  error.value = "";
}

async function openCreate() {
  confirmDeleteId.value = null;
  editingId.value = null;
  creating.value = true;
  draftName.value = "";
  error.value = "";
  void fetchSuggestions("");
  await nextTick();
  document.getElementById("catalogue-inline-input")?.focus();
}

async function openEdit(id: string, name: string) {
  confirmDeleteId.value = null;
  creating.value = false;
  editingId.value = id;
  draftName.value = name;
  error.value = "";
  await nextTick();
  document.getElementById("catalogue-inline-input")?.focus();
}

async function saveItem() {
  const name = draftName.value.trim();
  if (!name) {
    error.value = t("owner.catalogue.form.nameRequired");
    return;
  }
  if (saving.value) return;
  saving.value = true;
  error.value = "";
  const base = props.tab === "categories" ? "/categories" : "/units";
  try {
    if (editingId.value) {
      await auth.api(`${base}/${editingId.value}`, {
        method: "PATCH",
        body: { name },
      });
      toast.success(
        props.tab === "categories"
          ? t("owner.catalogue.form.categoryUpdated")
          : t("owner.catalogue.form.unitUpdated"),
      );
    } else {
      await auth.api(base, {
        method: "POST",
        body: { name },
      });
      toast.success(
        props.tab === "categories"
          ? t("owner.catalogue.form.categoryAdded")
          : t("owner.catalogue.form.unitAdded"),
      );
    }
    cancelInline();
    await loadData();
    emit("changed");
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : t("owner.catalogue.form.saveError");
  } finally {
    saving.value = false;
  }
}

async function confirmDelete(id: string) {
  deleting.value = true;
  const base = props.tab === "categories" ? "/categories" : "/units";
  try {
    await auth.api(`${base}/${id}`, { method: "DELETE" });
    toast.success(t("owner.catalogue.delete.success"));
    confirmDeleteId.value = null;
    await loadData();
    emit("changed");
  } catch (err) {
    toast.error(err instanceof ApiError ? err.message : t("owner.catalogue.delete.error"));
  } finally {
    deleting.value = false;
  }
}

watch(draftName, (val) => {
  if (creating.value) scheduleSuggestions(val);
});

watch(
  () => props.tab,
  () => {
    cancelInline();
    confirmDeleteId.value = null;
  },
);

defineExpose({ openCreate });

watch(() => auth.activeStoreId, loadData, { immediate: true });
</script>

<template>
  <div class="space-y-3">
    <Alert v-if="error" variant="destructive">
      {{ error }}
    </Alert>

    <Card class="overflow-hidden">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>{{ t("owner.catalogue.table.name") }}</TableHead>
            <TableHead v-if="props.tab === 'categories'">
              {{ t("owner.catalogue.table.slug") }}
            </TableHead>
            <TableHead v-if="canWrite" class="text-right">
              {{ t("owner.catalogue.table.actions") }}
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          <!-- Inline Add Row -->
          <TableRow v-if="creating">
            <TableCell :colspan="props.tab === 'categories' ? 2 : 1">
              <Input
                id="catalogue-inline-input"
                v-model="draftName"
                :placeholder="t('owner.catalogue.form.namePlaceholder')"
                class="h-8"
                @keydown.enter.prevent="saveItem"
                @keydown.esc.prevent="cancelInline"
              />
              <div v-if="filteredSuggestions.length > 0" class="mt-1.5 flex flex-wrap gap-1">
                <button
                  v-for="name in filteredSuggestions"
                  :key="name"
                  type="button"
                  :disabled="saving"
                  class="rounded-sm border border-border bg-muted/50 px-2 py-0.5 text-xs text-muted-foreground transition-colors hover:border-primary/40 hover:bg-muted hover:text-foreground"
                  @click="pickSuggestion(name)"
                >
                  + {{ name }}
                </button>
              </div>
            </TableCell>
            <TableCell class="text-right whitespace-nowrap space-x-1">
              <Button size="sm" :disabled="saving" @click="saveItem">
                <Check class="h-3.5 w-3.5" />
              </Button>
              <Button variant="ghost" size="sm" :disabled="saving" @click="cancelInline">
                <X class="h-3.5 w-3.5" />
              </Button>
            </TableCell>
          </TableRow>

          <TableRow v-if="loading">
            <TableCell :colspan="canWrite ? 3 : 2" class="py-8 text-center text-muted-foreground">
              {{ t("owner.catalogue.loading") }}
            </TableCell>
          </TableRow>

          <TableRow v-else-if="items.length === 0 && !creating">
            <TableCell :colspan="canWrite ? 3 : 2" class="p-0">
              <EmptyState
                compact
                :icon="props.tab === 'categories' ? Tags : Ruler"
                :title="
                  props.tab === 'categories'
                    ? t('owner.catalogue.emptyCategoriesTitle')
                    : t('owner.catalogue.emptyUnitsTitle')
                "
                :description="
                  props.tab === 'categories'
                    ? t('owner.catalogue.emptyCategoriesDescription')
                    : t('owner.catalogue.emptyUnitsDescription')
                "
              >
                <Button v-if="canWrite" size="sm" @click="openCreate">
                  <Plus class="size-3.5" />
                  {{
                    props.tab === "categories"
                      ? t("owner.catalogue.addCategory")
                      : t("owner.catalogue.addUnit")
                  }}
                </Button>
              </EmptyState>
            </TableCell>
          </TableRow>

          <template v-else>
            <TableRow v-for="item in items" :key="item.id">
              <template v-if="editingId === item.id">
                <TableCell :colspan="props.tab === 'categories' ? 2 : 1">
                  <Input
                    id="catalogue-inline-input"
                    v-model="draftName"
                    :placeholder="t('owner.catalogue.form.namePlaceholder')"
                    class="h-8"
                    @keydown.enter.prevent="saveItem"
                    @keydown.esc.prevent="cancelInline"
                  />
                </TableCell>
                <TableCell class="text-right whitespace-nowrap space-x-1">
                  <Button size="sm" :disabled="saving" @click="saveItem">
                    <Check class="h-3.5 w-3.5" />
                  </Button>
                  <Button variant="ghost" size="sm" :disabled="saving" @click="cancelInline">
                    <X class="h-3.5 w-3.5" />
                  </Button>
                </TableCell>
              </template>
              <template v-else>
                <TableCell class="font-medium text-foreground">{{ item.name }}</TableCell>
                <TableCell
                  v-if="props.tab === 'categories'"
                  class="font-mono text-xs text-muted-foreground"
                >
                  {{ "slug" in item ? item.slug : "" }}
                </TableCell>
                <TableCell v-if="canWrite" class="text-right whitespace-nowrap space-x-1">
                  <template v-if="confirmDeleteId === item.id">
                    <Button
                      variant="destructive"
                      size="sm"
                      :disabled="deleting"
                      @click="confirmDelete(item.id)"
                    >
                      {{ t("owner.catalogue.delete.confirm") }}
                    </Button>
                    <Button
                      variant="ghost"
                      size="sm"
                      :disabled="deleting"
                      @click="confirmDeleteId = null"
                    >
                      {{ t("owner.catalogue.delete.cancel") }}
                    </Button>
                  </template>
                  <template v-else>
                    <Button variant="ghost" size="sm" @click="openEdit(item.id, item.name)">
                      <Pencil class="h-3.5 w-3.5" />
                    </Button>
                    <Button
                      variant="ghost"
                      size="sm"
                      class="text-destructive hover:text-destructive"
                      @click="confirmDeleteId = item.id"
                    >
                      <Trash2 class="h-3.5 w-3.5" />
                    </Button>
                  </template>
                </TableCell>
              </template>
            </TableRow>
          </template>
        </TableBody>
      </Table>
    </Card>
  </div>
</template>
