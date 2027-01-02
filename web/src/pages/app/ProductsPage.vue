<script setup lang="ts">
import { computed, reactive, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import {
  ArrowLeftRight,
  Camera,
  Download,
  History,
  ImagePlus,
  Loader2,
  Package,
  Pencil,
  Plus,
  QrCode,
  Search,
  Tags,
  Trash2,
  Upload,
} from "@lucide/vue";
import BarcodeScannerDialog from "@/components/products/BarcodeScannerDialog.vue";
import CatalogueManager from "@/components/products/CatalogueManager.vue";
import Alert from "@/components/ui/Alert.vue";
import Button from "@/components/ui/Button.vue";
import { Card } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import EmptyState from "@/components/ui/EmptyState.vue";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import Field from "@/components/ui/Field.vue";
import Input from "@/components/ui/Input.vue";
import PageHeader from "@/components/ui/PageHeader.vue";
import Select from "@/components/ui/Select.vue";
import Dialog from "@/components/ui/Dialog.vue";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { useAuthStore } from "@/stores/auth";
import { useSwrCacheStore } from "@/stores/swrCache";
import { useToastStore } from "@/stores/toast";
import { ApiError, isMockMode, resolveMediaUrl } from "@/lib/api";
import { compressImageFile } from "@/lib/compressImage";
import { printQrSheet } from "@/lib/qrCard";
import { formatDateTime, formatIDR, formatNumber } from "@/lib/utils";
import type {
  CategoryDTO,
  Envelope,
  ImportReportDTO,
  ProductDTO,
  StockMovementDTO,
  UnitDTO,
} from "@/lib/types";

const ALL_CATEGORIES = "__all__";

const { t } = useI18n();
const auth = useAuthStore();
const cache = useSwrCacheStore();
const toast = useToastStore();
const manageCatalogueOpen = ref(false);
const manageCatalogueTab = ref<"categories" | "units">("categories");
const catalogueManagerRef = ref<InstanceType<typeof CatalogueManager> | null>(null);
const inlineCreateKind = ref<"categories" | "units" | null>(null);
const inlineCreateName = ref("");
const inlineSuggestions = ref<string[]>([]);
let inlineSuggestTimer: ReturnType<typeof setTimeout> | null = null;
const inlineCreateBusy = ref(false);

const filteredInlineSuggestions = computed(() => {
  const list = inlineCreateKind.value === "categories" ? categoriesList.value : unitsList.value;
  const existing = new Set(list.map((i) => i.name.trim().toLowerCase()));
  return inlineSuggestions.value.filter((name) => !existing.has(name.trim().toLowerCase()));
});

async function fetchInlineSuggestions(kind: "categories" | "units", query: string) {
  const q = query.trim();
  const url = q
    ? `/${kind}/suggestions?q=${encodeURIComponent(q)}&limit=10`
    : `/${kind}/suggestions?limit=10`;
  try {
    const res = await auth.api<{ data: string[] }>(url);
    if (inlineCreateKind.value === kind) {
      inlineSuggestions.value = res.data ?? [];
    }
  } catch {
    if (inlineCreateKind.value === kind) inlineSuggestions.value = [];
  }
}

watch(inlineCreateName, (val) => {
  const kind = inlineCreateKind.value;
  if (!kind) return;
  if (inlineSuggestTimer) clearTimeout(inlineSuggestTimer);
  inlineSuggestTimer = setTimeout(() => {
    void fetchInlineSuggestions(kind, val);
  }, 180);
});

function toggleInlineCreate(kind: "categories" | "units") {
  if (inlineSuggestTimer) clearTimeout(inlineSuggestTimer);
  if (inlineCreateKind.value === kind) {
    inlineCreateKind.value = null;
    inlineCreateName.value = "";
    inlineSuggestions.value = [];
  } else {
    inlineCreateKind.value = kind;
    inlineCreateName.value = "";
    inlineSuggestions.value = [];
    void fetchInlineSuggestions(kind, "");
  }
}

function pickInlineSuggestion(name: string) {
  inlineCreateName.value = name;
  void submitInlineCreate();
}

async function submitInlineCreate() {
  const kind = inlineCreateKind.value;
  const name = inlineCreateName.value.trim();
  if (!kind || !name || inlineCreateBusy.value) return;
  inlineCreateBusy.value = true;
  try {
    if (kind === "categories") {
      const created = await auth.api<CategoryDTO>("/categories", {
        method: "POST",
        body: { name },
      });
      if (!categoriesList.value.some((c) => c.id === created.id)) {
        categoriesList.value = [...categoriesList.value, created];
      }
      form.categoryId = created.id;
      toast.success(t("owner.catalogue.form.categoryAdded"));
    } else {
      const created = await auth.api<UnitDTO>("/units", {
        method: "POST",
        body: { name },
      });
      if (!unitsList.value.some((u) => u.id === created.id)) {
        unitsList.value = [...unitsList.value, created];
      }
      form.unitId = created.id;
      toast.success(t("owner.catalogue.form.unitAdded"));
    }
    inlineCreateKind.value = null;
    inlineCreateName.value = "";
    inlineSuggestions.value = [];
  } catch (err) {
    formError.value = err instanceof ApiError ? err.message : t("owner.catalogue.form.saveError");
  } finally {
    inlineCreateBusy.value = false;
  }
}

const products = ref<ProductDTO[]>([]);
const categoriesList = ref<CategoryDTO[]>([]);
const unitsList = ref<UnitDTO[]>([]);
const search = ref("");
const selectedCategory = ref(ALL_CATEGORIES);
const lowStockOnly = ref(false);
const loading = ref(false);
const error = ref("");

// Create / Edit modal
const modalOpen = ref(false);
const editingId = ref<string | null>(null);
const saving = ref(false);
const formError = ref("");

const form = reactive({
  name: "",
  code: "",
  barcode: "",
  categoryId: "",
  unitId: "",
  sellPrice: "0",
  buyPrice: "",
  openingStock: "0",
  minStock: "0",
  imageUrl: "",
  description: "",
});
const initialImageUrl = ref("");
const imagePreviewError = ref(false);

// Stock Adjust modal
const adjustOpen = ref(false);
const adjustTarget = ref<ProductDTO | null>(null);
const adjustType = ref<"adjustment" | "opname">("adjustment");
const adjustValue = ref("0");
const adjustNote = ref("");
const adjustSaving = ref(false);
const adjustError = ref("");

// Movements modal
const movementsOpen = ref(false);
const movementsTarget = ref<ProductDTO | null>(null);
const movements = ref<StockMovementDTO[]>([]);
const movementsLoading = ref(false);

// Import modal
const importOpen = ref(false);
const importFile = ref<File | null>(null);
const importBusy = ref(false);
const importReport = ref<ImportReportDTO | null>(null);
const importError = ref("");

// Delete confirm
const deleteTarget = ref<ProductDTO | null>(null);
const deleting = ref(false);

// Printable QR sheet modal
const printingQr = ref(false);

// Camera barcode scanner modal (for form input)
const barcodeScannerOpen = ref(false);
const barcodeLookingUp = ref(false);
const barcodeHint = ref("");

async function lookupBarcode(rawCode?: string) {
  const code = (rawCode ?? form.barcode).trim();
  if (!code || barcodeLookingUp.value) return;
  barcodeLookingUp.value = true;
  barcodeHint.value = "";
  try {
    const res = await auth.api<{
      barcode: string;
      name?: string;
      code?: string;
      imageUrl?: string;
    }>(`/products/lookup?barcode=${encodeURIComponent(code)}`);
    if (!modalOpen.value || form.barcode.trim() !== code) return;
    if (res.name && !form.name.trim()) {
      form.name = res.name;
    }
    if (res.code && !form.code.trim()) {
      form.code = res.code;
    }
    if (res.imageUrl && !form.imageUrl.trim()) {
      form.imageUrl = res.imageUrl;
      imagePreviewError.value = false;
    }
    if (res.name) {
      toast.success(t("owner.products.form.barcodeFoundToast", { name: res.name }));
    }
  } catch (err) {
    if (!modalOpen.value || form.barcode.trim() !== code) return;
    if (err instanceof ApiError && err.status === 404) {
      barcodeHint.value = t("owner.products.form.barcodeNotFoundToast");
    } else {
      barcodeHint.value =
        err instanceof ApiError ? err.message : t("owner.products.form.barcodeNotFoundToast");
    }
  } finally {
    barcodeLookingUp.value = false;
  }
}

function handleBarcodeDecoded(code: string) {
  form.barcode = code;
  if (!editingId.value || !form.name.trim()) {
    void lookupBarcode(code);
  }
}

const categories = computed(() => {
  const unique = new Set<string>();
  for (const p of products.value) {
    if (p.categoryName) unique.add(p.categoryName);
  }
  return [ALL_CATEGORIES, ...Array.from(unique).sort((a, b) => a.localeCompare(b))];
});

const filteredProducts = computed(() => {
  const q = search.value.trim().toLowerCase();
  return products.value.filter((p) => {
    const matchLow = !lowStockOnly.value || p.stock <= (p.minStock ?? 0);
    const matchCategory =
      selectedCategory.value === ALL_CATEGORIES || p.categoryName === selectedCategory.value;
    const matchSearch =
      !q ||
      p.name.toLowerCase().includes(q) ||
      (p.code ?? "").toLowerCase().includes(q) ||
      (p.barcode ?? "").toLowerCase().includes(q);
    return matchLow && matchCategory && matchSearch;
  });
});

const isAdmin = computed(() => auth.hasMinRole("admin"));
const canEditHpp = isAdmin;

function openCreate() {
  editingId.value = null;
  form.name = "";
  form.code = "";
  form.barcode = "";
  form.categoryId = "";
  form.unitId = "";
  form.sellPrice = "0";
  form.buyPrice = "";
  form.openingStock = "0";
  form.minStock = "0";
  form.imageUrl = "";
  initialImageUrl.value = "";
  imagePreviewError.value = false;
  form.description = "";
  formError.value = "";
  barcodeHint.value = "";
  modalOpen.value = true;
}

function openEdit(product: ProductDTO) {
  editingId.value = product.id;
  form.name = product.name;
  form.code = product.code ?? "";
  form.barcode = product.barcode ?? "";
  form.categoryId = product.categoryId ?? "";
  form.unitId = product.unitId ?? "";
  form.sellPrice = String(product.sellPrice);
  form.buyPrice = product.buyPrice !== undefined ? String(product.buyPrice) : "";
  form.openingStock = String(product.stock);
  form.minStock = String(product.minStock ?? 0);
  const externalImg = product.imageUrl?.startsWith("https://") ? product.imageUrl : "";
  form.imageUrl = externalImg;
  initialImageUrl.value = externalImg;
  imagePreviewError.value = false;
  form.description = product.description ?? "";
  formError.value = "";
  barcodeHint.value = "";
  modalOpen.value = true;
}

async function saveProduct() {
  saving.value = true;
  formError.value = "";
  const trimmedImageUrl = form.imageUrl.trim();
  const payload: Record<string, unknown> = {
    name: form.name.trim(),
    code: form.code.trim() || undefined,
    barcode: form.barcode.trim() || undefined,
    categoryId: form.categoryId || undefined,
    unitId: form.unitId || undefined,
    sellPrice: Number(form.sellPrice || 0),
    minStock: Number(form.minStock || 0),
    description: form.description.trim() || undefined,
  };
  if (!editingId.value) {
    if (trimmedImageUrl) {
      payload.imageUrl = trimmedImageUrl;
    }
  } else if (trimmedImageUrl !== initialImageUrl.value) {
    payload.imageUrl = trimmedImageUrl;
  }
  if (canEditHpp.value && form.buyPrice !== "") {
    payload.buyPrice = Number(form.buyPrice);
  }
  if (!editingId.value) {
    payload.openingStock = Number(form.openingStock || 0);
  }

  try {
    if (editingId.value) {
      await auth.api(`/products/${editingId.value}`, {
        method: "PATCH",
        body: payload,
      });
    } else {
      await auth.api("/products", {
        method: "POST",
        body: payload,
      });
    }
    modalOpen.value = false;
    toast.success(
      editingId.value
        ? t("owner.products.form.updatedToast")
        : t("owner.products.form.createdToast"),
    );
    await loadProducts();
  } catch (err) {
    formError.value = err instanceof ApiError ? err.message : t("owner.products.form.saveError");
  } finally {
    saving.value = false;
  }
}

const adjustTypeModel = computed({
  get: () => adjustType.value,
  set: (val: unknown) => {
    if (val === "adjustment" || val === "opname") {
      adjustType.value = val;
      if (val === "opname" && adjustTarget.value) {
        adjustValue.value = String(adjustTarget.value.stock);
      } else if (val === "adjustment") {
        adjustValue.value = "0";
      }
    }
  },
});

const adjustPreviewStock = computed(() => {
  if (!adjustTarget.value) return null;
  const num = Math.round(Number(adjustValue.value || 0));
  if (!Number.isFinite(num)) return null;
  return adjustType.value === "opname" ? num : adjustTarget.value.stock + num;
});

function openAdjust(product: ProductDTO) {
  adjustTarget.value = product;
  adjustType.value = "adjustment";
  adjustValue.value = "0";
  adjustNote.value = "";
  adjustError.value = "";
  adjustOpen.value = true;
}

async function submitAdjust() {
  if (!adjustTarget.value) return;
  const note = adjustNote.value.trim();
  const num = Math.round(Number(adjustValue.value));
  adjustSaving.value = true;
  adjustError.value = "";
  const body =
    adjustType.value === "opname"
      ? { type: "opname", targetQty: num, note }
      : { type: "adjustment", delta: num, note };
  try {
    await auth.api(`/products/${adjustTarget.value.id}/stock-adjust`, {
      method: "POST",
      body,
    });
    adjustOpen.value = false;
    toast.success(t("owner.products.adjust.success"));
    await loadProducts();
  } catch (err) {
    adjustError.value = err instanceof ApiError ? err.message : t("owner.products.adjust.error");
  } finally {
    adjustSaving.value = false;
  }
}

async function openMovements(product: ProductDTO) {
  movementsTarget.value = product;
  movementsOpen.value = true;
  movementsLoading.value = true;
  movements.value = [];
  try {
    const res = await auth.api<Envelope<StockMovementDTO>>(`/products/${product.id}/movements`);
    movements.value = res.data ?? [];
  } catch {
    movements.value = [];
  } finally {
    movementsLoading.value = false;
  }
}

function productInitials(name: string) {
  const trimmed = name.trim();
  if (!trimmed) return "?";
  return trimmed
    .split(/\s+/)
    .slice(0, 2)
    .map((part) => part[0]?.toUpperCase() ?? "")
    .join("");
}

async function uploadImage(product: ProductDTO, event: Event) {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = "";
  if (!file) return;
  const compressed = await compressImageFile(file);
  const fd = new FormData();
  fd.append("file", compressed);
  try {
    await auth.api(`/products/${product.id}/image`, { method: "POST", body: fd });
    toast.success(t("owner.products.image.uploadSuccess"));
    await loadProducts();
  } catch (err) {
    toast.error(err instanceof ApiError ? err.message : t("owner.products.image.uploadError"));
  }
}

async function confirmDelete() {
  if (!deleteTarget.value) return;
  deleting.value = true;
  try {
    await auth.api(`/products/${deleteTarget.value.id}`, { method: "DELETE" });
    deleteTarget.value = null;
    toast.success(t("owner.products.delete.success"));
    await loadProducts();
  } catch (err) {
    toast.error(err instanceof ApiError ? err.message : t("owner.products.delete.error"));
  } finally {
    deleting.value = false;
  }
}

async function downloadImportTemplate() {
  try {
    const blob = await auth.api<Blob>("/products/import-template", { responseType: "blob" });
    triggerDownload(blob, "template-import-barang.xlsx");
    toast.success(t("owner.products.importModal.templateSuccess"));
  } catch (err) {
    toast.error(
      err instanceof ApiError ? err.message : t("owner.products.importModal.templateError"),
    );
  }
}

function onImportFileChange(event: Event) {
  const input = event.target as HTMLInputElement;
  importFile.value = input.files?.[0] ?? null;
}

async function submitImport() {
  if (!importFile.value && !isMockMode) {
    importError.value = t("owner.products.importModal.fileRequired");
    return;
  }
  importBusy.value = true;
  importError.value = "";
  importReport.value = null;
  try {
    const fd = new FormData();
    if (importFile.value) fd.append("file", importFile.value);
    const report = await auth.api<ImportReportDTO>("/products/import", {
      method: "POST",
      body: fd,
    });
    importReport.value = report;
    toast.success(
      t("owner.products.importModal.successToast", {
        created: report.created,
        updated: report.updated,
      }),
    );
    await loadProducts();
  } catch (err) {
    importError.value =
      err instanceof ApiError ? err.message : t("owner.products.importModal.error");
  } finally {
    importBusy.value = false;
  }
}

async function loadProducts() {
  const cacheKey = `products:${auth.activeStoreId ?? "none"}`;
  type ProductsSnapshot = {
    products: ProductDTO[];
    categories: CategoryDTO[];
    units: UnitDTO[];
  };
  cache.apply<ProductsSnapshot>(cacheKey, loading, (snap) => {
    products.value = snap.products;
    categoriesList.value = snap.categories;
    unitsList.value = snap.units;
  });
  error.value = "";
  try {
    const [prodRes, catRes, unitRes] = await Promise.all([
      auth.api<Envelope<ProductDTO>>("/products?perPage=100"),
      auth.api<Envelope<CategoryDTO>>("/categories").catch(() => ({ data: [] })),
      auth.api<Envelope<UnitDTO>>("/units").catch(() => ({ data: [] })),
    ]);
    products.value = prodRes.data ?? [];
    categoriesList.value = catRes.data ?? [];
    unitsList.value = unitRes.data ?? [];
    cache.set<ProductsSnapshot>(cacheKey, {
      products: products.value,
      categories: categoriesList.value,
      units: unitsList.value,
    });
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : t("owner.products.loadError");
  } finally {
    loading.value = false;
  }
}

function triggerDownload(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  a.click();
  URL.revokeObjectURL(url);
}

async function exportCatalog() {
  try {
    const blob = await auth.api<Blob>("/products/export", { responseType: "blob" });
    triggerDownload(blob, "barang.xlsx");
    toast.success(t("owner.products.exportSuccess"));
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : t("owner.products.exportError");
  }
}

const selectedIds = ref<Set<string>>(new Set());

const selectedProducts = computed(() =>
  filteredProducts.value.filter((p) => selectedIds.value.has(p.id)),
);

const allSelected = computed(
  () =>
    filteredProducts.value.length > 0 &&
    filteredProducts.value.every((p) => selectedIds.value.has(p.id)),
);

const qrSheetProducts = computed(() =>
  selectedProducts.value.length > 0 ? selectedProducts.value : filteredProducts.value,
);

function toggleSelectAll(checked: boolean | "indeterminate") {
  if (checked === true) {
    selectedIds.value = new Set(filteredProducts.value.map((p) => p.id));
  } else {
    selectedIds.value = new Set();
  }
}

function toggleSelectProduct(id: string, checked: boolean | "indeterminate") {
  const next = new Set(selectedIds.value);
  if (checked === true) next.add(id);
  else next.delete(id);
  selectedIds.value = next;
}

async function handlePrintQr() {
  const ready = qrSheetProducts.value
    .map((p) => ({
      code: (p.barcode || p.code || "").trim(),
      name: p.name,
      price: formatIDR(p.sellPrice),
    }))
    .filter((item) => item.code !== "");

  if (ready.length === 0) {
    toast.error(t("owner.products.qrSheet.empty"));
    return;
  }

  printingQr.value = true;
  try {
    const opened = await printQrSheet(auth.activeStore?.name || "Tunaique", ready);
    if (!opened) toast.error(t("owner.products.qrSheet.popupBlocked"));
  } catch {
    toast.error(t("owner.products.qrSheet.generateError"));
  } finally {
    printingQr.value = false;
  }
}

watch(() => auth.activeStoreId, loadProducts, { immediate: true });
</script>

<template>
  <div class="space-y-6">
    <PageHeader :title="t('owner.products.title')" :subtitle="t('owner.products.subtitle')">
      <template #actions>
        <Button
          v-if="isAdmin"
          variant="outline"
          @click="
            importReport = null;
            importError = '';
            importOpen = true;
          "
        >
          <Upload class="h-4 w-4" />
          {{ t("owner.products.import") }}
        </Button>
        <Button variant="outline" @click="exportCatalog">
          <Download class="h-4 w-4" />
          {{ t("owner.products.export") }}
        </Button>
        <Button @click="openCreate">
          <Plus class="h-4 w-4" />
          {{ t("owner.products.addProduct") }}
        </Button>
      </template>
    </PageHeader>

    <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
      <div class="flex flex-wrap items-center gap-2 flex-1">
        <div class="max-w-xs w-full">
          <Input v-model="search" :placeholder="t('owner.products.searchPlaceholder')">
            <template #prefix>
              <Search class="size-4" />
            </template>
          </Input>
        </div>
        <Select v-model="selectedCategory" :aria-label="t('owner.products.categoryFilterAria')">
          <option v-for="cat in categories" :key="cat" :value="cat">
            {{ cat === ALL_CATEGORIES ? t("owner.products.allCategories") : cat }}
          </option>
        </Select>
        <Button
          v-if="isAdmin"
          type="button"
          variant="outline"
          size="icon"
          class="shrink-0"
          :title="t('owner.catalogue.title')"
          :aria-label="t('owner.catalogue.title')"
          @click="manageCatalogueOpen = true"
        >
          <Tags class="size-4" />
        </Button>
        <button
          type="button"
          :class="[
            'h-10 rounded-sm border px-3 text-xs font-medium transition-colors',
            lowStockOnly
              ? 'border-amber-500 bg-amber-500/15 text-amber-700'
              : 'border-border bg-card text-muted-foreground hover:text-foreground',
          ]"
          @click="lowStockOnly = !lowStockOnly"
        >
          {{ t("owner.products.lowStockOnly") }}
        </button>
        <Button
          variant="outline"
          class="h-10 gap-1.5 text-xs"
          :disabled="printingQr || qrSheetProducts.length === 0"
          @click="handlePrintQr"
        >
          <Loader2 v-if="printingQr" class="h-3.5 w-3.5 animate-spin" />
          <QrCode v-else class="h-3.5 w-3.5" />
          {{ t("owner.products.qrSheet.button") }}
          <span v-if="selectedProducts.length > 0" class="font-mono">
            ({{ selectedProducts.length }})
          </span>
        </Button>
      </div>
    </div>

    <Alert v-if="error" variant="destructive">
      {{ error }}
    </Alert>

    <Card class="overflow-x-auto">
      <Table class="min-w-200">
        <TableHeader>
          <TableRow>
            <TableHead class="w-10">
              <Checkbox
                :model-value="allSelected"
                :aria-label="
                  t('owner.products.qrSheet.selectAll', {
                    selected: selectedProducts.length,
                    total: filteredProducts.length,
                  })
                "
                @update:model-value="toggleSelectAll"
              />
            </TableHead>
            <TableHead>{{ t("owner.products.table.product") }}</TableHead>
            <TableHead>{{ t("owner.products.table.codeBarcode") }}</TableHead>
            <TableHead class="text-right">{{ t("owner.products.table.sellPrice") }}</TableHead>
            <TableHead v-if="canEditHpp" class="text-right">
              {{ t("owner.products.table.buyPrice") }}
            </TableHead>
            <TableHead class="text-right">{{ t("owner.products.table.stock") }}</TableHead>
            <TableHead class="text-right">{{ t("owner.products.table.actions") }}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          <template v-if="loading">
            <TableRow v-for="n in 3" :key="n">
              <TableCell :colspan="canEditHpp ? 7 : 6">
                <Skeleton class="h-5 w-full" />
              </TableCell>
            </TableRow>
          </template>
          <TableRow v-else-if="filteredProducts.length === 0">
            <TableCell :colspan="canEditHpp ? 7 : 6" class="p-0">
              <EmptyState
                v-if="search || selectedCategory !== ALL_CATEGORIES || lowStockOnly"
                :icon="Search"
                :title="t('owner.products.emptyFilteredTitle')"
                :description="t('owner.products.emptyFilteredDescription')"
              >
                <Button
                  variant="outline"
                  size="sm"
                  @click="
                    search = '';
                    selectedCategory = ALL_CATEGORIES;
                    lowStockOnly = false;
                  "
                >
                  {{ t("owner.products.resetFilter") }}
                </Button>
              </EmptyState>
              <EmptyState
                v-else
                :icon="Package"
                :title="t('owner.products.emptyTitle')"
                :description="t('owner.products.emptyDescription')"
              >
                <Button size="sm" @click="openCreate">
                  <Plus class="size-3.5" />
                  {{ t("owner.products.addFirstProduct") }}
                </Button>
              </EmptyState>
            </TableCell>
          </TableRow>
          <TableRow v-for="p in filteredProducts" :key="p.id">
            <TableCell class="w-10">
              <Checkbox
                :model-value="selectedIds.has(p.id)"
                :aria-label="p.name"
                @update:model-value="toggleSelectProduct(p.id, $event)"
              />
            </TableCell>
            <TableCell>
              <div class="flex items-center gap-3">
                <label
                  class="group relative flex size-9 shrink-0 cursor-pointer items-center justify-center overflow-hidden rounded-sm border border-border bg-muted text-xs font-semibold text-foreground"
                  :title="t('owner.products.actions.uploadImage')"
                >
                  <img
                    v-if="p.imageUrl"
                    :src="resolveMediaUrl(p.imageUrl)"
                    :alt="p.name"
                    class="size-full object-cover"
                  />
                  <span v-else>{{ productInitials(p.name) }}</span>
                  <span
                    class="absolute inset-0 flex items-center justify-center bg-background/70 text-foreground opacity-0 transition-opacity group-hover:opacity-100"
                  >
                    <ImagePlus class="size-3.5" />
                  </span>
                  <input
                    type="file"
                    accept="image/*"
                    class="hidden"
                    @change="uploadImage(p, $event)"
                  />
                </label>
                <div>
                  <p class="font-medium text-foreground">{{ p.name }}</p>
                  <p v-if="p.categoryName || p.unitName" class="text-xs text-muted-foreground">
                    {{ [p.categoryName, p.unitName].filter(Boolean).join(" · ") }}
                  </p>
                </div>
              </div>
            </TableCell>
            <TableCell class="font-mono text-xs text-muted-foreground">
              <p>{{ p.code || p.barcode || "—" }}</p>
              <p v-if="p.code && p.barcode && p.code !== p.barcode" class="opacity-70">
                {{ p.barcode }}
              </p>
            </TableCell>
            <TableCell class="text-right font-mono tabular-nums text-foreground">
              {{ formatIDR(p.sellPrice) }}
            </TableCell>
            <TableCell
              v-if="canEditHpp"
              class="text-right font-mono tabular-nums text-muted-foreground"
            >
              {{ p.buyPrice !== undefined ? formatIDR(p.buyPrice) : "—" }}
            </TableCell>
            <TableCell
              class="text-right font-mono tabular-nums"
              :class="
                p.stock <= (p.minStock ?? 0)
                  ? 'font-semibold text-amber-600 dark:text-amber-400'
                  : 'text-foreground'
              "
            >
              {{ formatNumber(p.stock) }}
            </TableCell>
            <TableCell class="text-right whitespace-nowrap space-x-0.5">
              <Button
                variant="ghost"
                size="sm"
                :title="t('owner.products.actions.adjustStock')"
                @click="openAdjust(p)"
              >
                <ArrowLeftRight class="h-3.5 w-3.5" />
              </Button>
              <Button
                variant="ghost"
                size="sm"
                :title="t('owner.products.actions.stockHistory')"
                @click="openMovements(p)"
              >
                <History class="h-3.5 w-3.5" />
              </Button>
              <Button
                variant="ghost"
                size="sm"
                :title="t('owner.products.actions.edit')"
                @click="openEdit(p)"
              >
                <Pencil class="h-3.5 w-3.5" />
              </Button>
              <Button
                v-if="isAdmin"
                variant="ghost"
                size="sm"
                :title="t('owner.products.actions.delete')"
                class="text-destructive hover:text-destructive"
                @click="deleteTarget = p"
              >
                <Trash2 class="h-3.5 w-3.5" />
              </Button>
            </TableCell>
          </TableRow>
        </TableBody>
      </Table>
    </Card>

    <!-- Create / Edit Product Dialog -->
    <Dialog
      v-model:open="modalOpen"
      :title="editingId ? t('owner.products.form.titleEdit') : t('owner.products.form.titleCreate')"
      :description="t('owner.products.form.description')"
    >
      <form class="space-y-4" @submit.prevent="saveProduct">
        <Alert v-if="formError" variant="destructive">
          {{ formError }}
        </Alert>
        <Field v-slot="{ id }" :label="t('owner.products.form.nameLabel')">
          <Input
            :id="id"
            v-model="form.name"
            required
            :placeholder="t('owner.products.form.namePlaceholder')"
          />
        </Field>
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <Field v-slot="{ id }" :label="t('owner.products.form.codeLabel')">
            <Input
              :id="id"
              v-model="form.code"
              :placeholder="t('owner.products.form.codePlaceholder')"
              class="font-mono"
            />
          </Field>
          <Field v-slot="{ id }" :label="t('owner.products.form.barcodeLabel')">
            <div class="flex items-center gap-1.5">
              <Input
                :id="id"
                v-model="form.barcode"
                :placeholder="t('owner.products.form.barcodePlaceholder')"
                class="font-mono flex-1"
                @keydown.enter.prevent="lookupBarcode()"
              />
              <Button
                type="button"
                variant="outline"
                size="icon"
                class="shrink-0"
                :disabled="barcodeLookingUp || !form.barcode.trim()"
                :title="t('owner.products.form.barcodeLookupTitle')"
                :aria-label="t('owner.products.form.barcodeLookupTitle')"
                @click="lookupBarcode()"
              >
                <Loader2 v-if="barcodeLookingUp" class="h-4 w-4 animate-spin" />
                <Search v-else class="h-4 w-4" />
              </Button>
              <Button
                type="button"
                variant="outline"
                size="icon"
                class="shrink-0"
                :title="t('owner.products.scanner.buttonTitle')"
                :aria-label="t('owner.products.scanner.buttonTitle')"
                @click="barcodeScannerOpen = true"
              >
                <Camera class="h-4 w-4" />
              </Button>
            </div>
            <p v-if="barcodeHint" class="mt-1 text-xs text-muted-foreground">{{ barcodeHint }}</p>
          </Field>
        </div>
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <Field v-slot="{ id }" :label="t('owner.products.form.categoryLabel')">
            <div class="flex items-center gap-1.5">
              <Select :id="id" v-model="form.categoryId" class="w-full flex-1">
                <option value="">{{ t("owner.products.form.noCategory") }}</option>
                <option v-for="c in categoriesList" :key="c.id" :value="c.id">{{ c.name }}</option>
              </Select>
              <Button
                v-if="isAdmin"
                type="button"
                variant="outline"
                size="icon"
                class="shrink-0"
                :title="t('owner.catalogue.addCategory')"
                :aria-label="t('owner.catalogue.addCategory')"
                @click="toggleInlineCreate('categories')"
              >
                <Plus class="size-4" />
              </Button>
            </div>
          </Field>
          <Field v-slot="{ id }" :label="t('owner.products.form.unitLabel')">
            <div class="flex items-center gap-1.5">
              <Select :id="id" v-model="form.unitId" class="w-full flex-1">
                <option value="">{{ t("owner.products.form.noUnit") }}</option>
                <option v-for="u in unitsList" :key="u.id" :value="u.id">{{ u.name }}</option>
              </Select>
              <Button
                v-if="isAdmin"
                type="button"
                variant="outline"
                size="icon"
                class="shrink-0"
                :title="t('owner.catalogue.addUnit')"
                :aria-label="t('owner.catalogue.addUnit')"
                @click="toggleInlineCreate('units')"
              >
                <Plus class="size-4" />
              </Button>
            </div>
          </Field>
        </div>
        <div
          v-if="inlineCreateKind"
          class="space-y-2 rounded-sm border border-border bg-muted/40 p-2"
        >
          <div class="flex items-center gap-2">
            <Input
              v-model="inlineCreateName"
              :placeholder="
                inlineCreateKind === 'categories'
                  ? t('owner.catalogue.form.addCategoryTitle')
                  : t('owner.catalogue.form.addUnitTitle')
              "
              class="h-9 flex-1 bg-background"
              @keydown.enter.prevent="submitInlineCreate"
            />
            <Button
              type="button"
              size="sm"
              :disabled="inlineCreateBusy || !inlineCreateName.trim()"
              @click="submitInlineCreate"
            >
              {{ t("owner.catalogue.form.save") }}
            </Button>
            <Button type="button" size="sm" variant="ghost" @click="inlineCreateKind = null">
              {{ t("owner.catalogue.form.cancel") }}
            </Button>
          </div>
          <div v-if="filteredInlineSuggestions.length > 0" class="flex flex-wrap gap-1">
            <button
              v-for="name in filteredInlineSuggestions"
              :key="name"
              type="button"
              :disabled="inlineCreateBusy"
              class="rounded-sm border border-border bg-background px-2 py-0.5 text-xs text-muted-foreground transition-colors hover:border-primary/40 hover:text-foreground"
              @click="pickInlineSuggestion(name)"
            >
              + {{ name }}
            </button>
          </div>
        </div>
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <Field v-slot="{ id }" :label="t('owner.products.form.sellPriceLabel')">
            <Input
              :id="id"
              v-model="form.sellPrice"
              type="number"
              min="0"
              required
              class="font-mono"
            />
          </Field>
          <Field v-if="canEditHpp" v-slot="{ id }" :label="t('owner.products.form.buyPriceLabel')">
            <Input :id="id" v-model="form.buyPrice" type="number" min="0" class="font-mono" />
          </Field>
        </div>
        <div
          :class="editingId ? 'grid grid-cols-1 gap-3' : 'grid grid-cols-1 sm:grid-cols-2 gap-3'"
        >
          <Field
            v-if="!editingId"
            v-slot="{ id }"
            :label="t('owner.products.form.openingStockLabel')"
          >
            <Input :id="id" v-model="form.openingStock" type="number" min="0" class="font-mono" />
          </Field>
          <Field v-slot="{ id }" :label="t('owner.products.form.minStockLabel')">
            <Input :id="id" v-model="form.minStock" type="number" min="0" class="font-mono" />
          </Field>
        </div>
        <Field v-slot="{ id }" :label="t('owner.products.form.imageUrlLabel')">
          <div class="flex items-center gap-2">
            <img
              v-if="form.imageUrl.trim() && !imagePreviewError"
              :src="resolveMediaUrl(form.imageUrl.trim())"
              :alt="form.name || 'Preview'"
              class="h-10 w-10 rounded-md object-cover border border-border shrink-0"
              @error="imagePreviewError = true"
            />
            <Input
              :id="id"
              v-model="form.imageUrl"
              type="url"
              :placeholder="t('owner.products.form.imageUrlPlaceholder')"
              class="flex-1"
              @input="imagePreviewError = false"
            />
          </div>
        </Field>
        <Field v-slot="{ id }" :label="t('owner.products.form.descriptionLabel')">
          <Input
            :id="id"
            v-model="form.description"
            :placeholder="t('owner.products.form.descriptionPlaceholder')"
          />
        </Field>
        <div class="flex justify-end gap-2 pt-2">
          <Button type="button" variant="outline" @click="modalOpen = false">
            {{ t("owner.products.form.cancel") }}
          </Button>
          <Button type="submit" :disabled="saving">
            {{
              saving
                ? t("owner.products.form.saving")
                : editingId
                  ? t("owner.products.form.saveChanges")
                  : t("owner.products.form.createSubmit")
            }}
          </Button>
        </div>
      </form>
    </Dialog>

    <!-- Stock Adjust Dialog -->
    <Dialog
      v-model:open="adjustOpen"
      :title="t('owner.products.adjust.title', { name: adjustTarget?.name ?? '' })"
      :description="
        t('owner.products.adjust.description', {
          stock: formatNumber(adjustTarget?.stock ?? 0),
        })
      "
    >
      <form class="space-y-4" @submit.prevent="submitAdjust">
        <Alert v-if="adjustError" variant="destructive">
          {{ adjustError }}
        </Alert>
        <ToggleGroup v-model="adjustTypeModel" type="single" class="w-full">
          <ToggleGroupItem value="adjustment" class="flex-1">
            {{ t("owner.products.adjust.typeAdjustment") }}
          </ToggleGroupItem>
          <ToggleGroupItem value="opname" class="flex-1">
            {{ t("owner.products.adjust.typeOpname") }}
          </ToggleGroupItem>
        </ToggleGroup>
        <Field
          v-slot="{ id }"
          :label="
            adjustType === 'opname'
              ? t('owner.products.adjust.valueLabelOpname')
              : t('owner.products.adjust.valueLabelAdjustment')
          "
        >
          <div class="flex items-center gap-3">
            <Input :id="id" v-model="adjustValue" type="number" required class="font-mono flex-1" />
            <span
              v-if="adjustPreviewStock !== null"
              class="shrink-0 whitespace-nowrap rounded-sm bg-muted px-2.5 py-2 text-xs font-mono text-muted-foreground"
            >
              {{ formatNumber(adjustTarget?.stock ?? 0) }} →
              <strong :class="adjustPreviewStock < 0 ? 'text-destructive' : 'text-foreground'">
                {{ formatNumber(adjustPreviewStock) }}
              </strong>
            </span>
          </div>
        </Field>
        <Field v-slot="{ id }" :label="t('owner.products.adjust.noteLabel')">
          <Input
            :id="id"
            v-model="adjustNote"
            :placeholder="t('owner.products.adjust.notePlaceholder')"
          />
        </Field>
        <div class="flex justify-end gap-2 pt-2">
          <Button type="button" variant="outline" @click="adjustOpen = false">
            {{ t("owner.products.adjust.cancel") }}
          </Button>
          <Button type="submit" :disabled="adjustSaving">
            {{
              adjustSaving ? t("owner.products.adjust.saving") : t("owner.products.adjust.submit")
            }}
          </Button>
        </div>
      </form>
    </Dialog>

    <!-- Movements History Dialog -->
    <Dialog
      v-model:open="movementsOpen"
      :title="t('owner.products.movements.title', { name: movementsTarget?.name ?? '' })"
      class="max-w-xl"
    >
      <div v-if="movementsLoading" class="py-6 text-center text-sm text-muted-foreground">
        {{ t("owner.products.movements.loading") }}
      </div>
      <EmptyState
        v-else-if="movements.length === 0"
        compact
        :icon="History"
        :title="t('owner.products.movements.emptyTitle')"
        :description="t('owner.products.movements.emptyDescription')"
      />
      <ul v-else class="divide-y divide-border text-xs">
        <li
          v-for="mv in movements"
          :key="mv.id"
          class="flex items-center justify-between gap-3 py-2.5"
        >
          <div>
            <p class="font-medium text-foreground uppercase">
              {{ mv.type }}
              <span class="font-normal normal-case text-muted-foreground"
                >— {{ mv.note || "—" }}</span
              >
            </p>
            <p class="text-xs text-muted-foreground">{{ formatDateTime(mv.createdAt) }}</p>
          </div>
          <div class="text-right font-mono shrink-0">
            <p
              :class="
                mv.qtyDelta >= 0
                  ? 'text-emerald-700 font-semibold'
                  : 'text-destructive font-semibold'
              "
            >
              {{ mv.qtyDelta >= 0 ? `+${mv.qtyDelta}` : mv.qtyDelta }}
            </p>
            <p class="text-xs text-muted-foreground">
              {{ t("owner.products.movements.remaining", { qty: mv.stockAfter }) }}
            </p>
          </div>
        </li>
      </ul>
    </Dialog>

    <!-- Import Dialog -->
    <Dialog v-model:open="importOpen" :title="t('owner.products.importModal.title')">
      <div class="space-y-4 text-sm">
        <p class="text-xs text-muted-foreground">
          {{ t("owner.products.importModal.description") }}
        </p>
        <Button variant="outline" size="sm" @click="downloadImportTemplate">
          <Download class="h-3.5 w-3.5" />
          {{ t("owner.products.importModal.downloadTemplate") }}
        </Button>
        <input
          type="file"
          accept=".xlsx"
          class="block w-full text-xs"
          @change="onImportFileChange"
        />
        <Alert v-if="importError" variant="destructive">
          {{ importError }}
        </Alert>
        <div
          v-if="importReport"
          class="rounded-sm border border-border bg-muted/40 p-3 text-xs space-y-2"
        >
          <p class="font-semibold text-foreground">
            {{
              t("owner.products.importModal.resultSummary", {
                created: importReport.created,
                updated: importReport.updated,
                failed: importReport.failed,
              })
            }}
          </p>
          <ul v-if="importReport.errors?.length" class="list-disc pl-4 text-destructive">
            <li v-for="e in importReport.errors" :key="e.row">
              {{
                t("owner.products.importModal.errorRow", {
                  row: e.row,
                  field: e.field || t("owner.products.importModal.generalField"),
                  message: e.message,
                })
              }}
            </li>
          </ul>
        </div>
        <div class="flex justify-end gap-2 pt-2">
          <Button variant="outline" @click="importOpen = false">
            {{ t("owner.products.importModal.close") }}
          </Button>
          <Button :disabled="importBusy" @click="submitImport">
            {{
              importBusy
                ? t("owner.products.importModal.importing")
                : t("owner.products.importModal.submit")
            }}
          </Button>
        </div>
      </div>
    </Dialog>

    <!-- Delete Confirm -->
    <Dialog
      :open="Boolean(deleteTarget)"
      :title="t('owner.products.delete.title')"
      :description="t('owner.products.delete.description', { name: deleteTarget?.name ?? '' })"
      @update:open="if (!$event) deleteTarget = null;"
    >
      <div class="flex justify-end gap-2 pt-2">
        <Button type="button" variant="outline" @click="deleteTarget = null">
          {{ t("owner.products.delete.cancel") }}
        </Button>
        <Button type="button" variant="destructive" :disabled="deleting" @click="confirmDelete">
          {{ deleting ? t("owner.products.delete.deleting") : t("owner.products.delete.confirm") }}
        </Button>
      </div>
    </Dialog>
    <Dialog
      v-model:open="manageCatalogueOpen"
      :title="t('owner.catalogue.title')"
      :description="t('owner.catalogue.subtitle')"
      class="max-w-xl"
    >
      <div class="space-y-4">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <Tabs v-model="manageCatalogueTab">
            <TabsList>
              <TabsTrigger value="categories">
                {{ t("owner.catalogue.tabCategories", { count: categoriesList.length }) }}
              </TabsTrigger>
              <TabsTrigger value="units">
                {{ t("owner.catalogue.tabUnits", { count: unitsList.length }) }}
              </TabsTrigger>
            </TabsList>
          </Tabs>
          <Button v-if="isAdmin" class="gap-1.5" @click="catalogueManagerRef?.openCreate()">
            <Plus class="h-4 w-4" />
            {{
              manageCatalogueTab === "categories"
                ? t("owner.catalogue.addCategory")
                : t("owner.catalogue.addUnit")
            }}
          </Button>
        </div>
        <CatalogueManager
          ref="catalogueManagerRef"
          :tab="manageCatalogueTab"
          @changed="loadProducts"
        />
      </div>
    </Dialog>

    <BarcodeScannerDialog v-model:open="barcodeScannerOpen" @decode="handleBarcodeDecoded" />
  </div>
</template>
