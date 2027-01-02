<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { Download, Monitor, Laptop, Smartphone } from "@lucide/vue";
import MarketingLayout from "@/layouts/MarketingLayout.vue";
import Alert from "@/components/ui/Alert.vue";
import Badge from "@/components/ui/Badge.vue";
import Button from "@/components/ui/Button.vue";
import { Card, CardContent } from "@/components/ui/card";
import InstallationGuide from "@/components/marketing/InstallationGuide.vue";
import { brand } from "@/config/brand";
import { useLatestRelease } from "@/composables/useLatestRelease";
import { formatDateTime } from "@/lib/utils";

const { t } = useI18n();
const { manifest, loading, unavailable, detectedOs, platformUrls } = useLatestRelease();

const platforms = computed(() => {
  const androidUrl = platformUrls.value.android;

  return [
    {
      id: "windows" as const,
      name: "Windows",
      subtitle: t("marketing.download.windowsSubtitle"),
      icon: Monitor,
      url: platformUrls.value.windows,
      beta: true,
      comingSoon: false,
      recommended: detectedOs.value === "windows",
    },
    {
      id: "macos" as const,
      name: "macOS",
      subtitle: t("marketing.download.macosSubtitle"),
      icon: Laptop,
      url: platformUrls.value.macos,
      beta: true,
      comingSoon: false,
      recommended: detectedOs.value === "macos",
    },
    {
      id: "android" as const,
      name: "Android",
      subtitle: t("marketing.download.androidSubtitle"),
      icon: Smartphone,
      url: androidUrl,
      beta: true,
      comingSoon: !loading.value && !androidUrl,
      recommended: detectedOs.value === "android",
    },
  ];
});
</script>

<template>
  <MarketingLayout>
    <section class="py-14 md:py-20 bg-background">
      <div class="mx-auto max-w-4xl px-4 md:px-6">
        <div class="text-center max-w-2xl mx-auto">
          <h1 class="text-3xl md:text-4xl font-bold tracking-tight text-foreground">
            {{ t("marketing.download.title") }}
          </h1>
          <p class="mt-3 text-muted-foreground">
            {{ t("marketing.download.subtitle") }}
          </p>
          <p
            v-if="manifest?.version"
            class="mt-4 inline-flex items-center gap-2 rounded-full bg-primary-soft px-3 py-1 text-xs font-mono font-medium text-primary"
          >
            {{
              t("marketing.download.latestVersion", {
                version: manifest.version,
              })
            }}
            <span v-if="manifest.pub_date" class="text-muted-foreground">
              · {{ formatDateTime(manifest.pub_date) }}
            </span>
          </p>
        </div>

        <Alert v-if="unavailable" variant="warning" class="mt-8">
          {{ t("marketing.download.unavailable") }}
        </Alert>

        <div class="mt-10 mx-auto max-w-3xl grid grid-cols-1 gap-4 md:grid-cols-3">
          <Card
            v-for="platform in platforms"
            :key="platform.id"
            :class="
              platform.comingSoon
                ? 'border-dashed bg-surface-subtle/60'
                : platform.recommended
                  ? 'border-primary ring-1 ring-primary/20'
                  : undefined
            "
          >
            <CardContent class="flex h-full flex-col justify-between gap-6">
              <div class="space-y-3">
                <div class="flex items-center justify-between gap-2">
                  <div
                    :class="[
                      'inline-flex h-10 w-10 items-center justify-center rounded-sm',
                      platform.recommended && !platform.comingSoon
                        ? 'bg-primary-soft text-primary'
                        : 'bg-muted text-foreground',
                    ]"
                  >
                    <component :is="platform.icon" class="h-5 w-5" />
                  </div>
                  <div class="flex flex-wrap items-center justify-end gap-1.5">
                    <Badge
                      v-if="platform.beta"
                      variant="outline"
                      class="border-amber-500/40 bg-amber-500/10 text-[11px] font-medium text-amber-700 dark:text-amber-400"
                    >
                      {{ t("marketing.download.betaBadge") }}
                    </Badge>
                    <span
                      v-if="platform.comingSoon"
                      class="rounded-full border border-border bg-background px-2.5 py-0.5 text-[11px] font-medium text-muted-foreground"
                    >
                      {{ t("marketing.download.comingSoonBadge") }}
                    </span>
                  </div>
                </div>
                <div>
                  <h2 class="text-lg font-semibold text-foreground">
                    {{ platform.name }}
                  </h2>
                  <p class="text-xs text-muted-foreground">
                    {{ platform.subtitle }}
                  </p>
                  <p
                    v-if="platform.id === 'android'"
                    class="mt-2 text-xs leading-relaxed text-muted-foreground"
                  >
                    {{ t("marketing.download.androidNote") }}
                  </p>
                </div>
              </div>

              <Button v-if="platform.comingSoon" variant="outline" class="w-full" disabled>
                {{ t("marketing.download.comingSoonBtn") }}
              </Button>
              <a v-else-if="platform.url && !loading" :href="platform.url" class="block">
                <Button
                  :variant="!detectedOs || platform.recommended ? 'default' : 'outline'"
                  class="w-full"
                >
                  <Download class="h-4 w-4" />
                  {{
                    t("marketing.download.downloadBtn", {
                      platform: platform.name,
                    })
                  }}
                </Button>
              </a>
              <a v-else :href="`mailto:${brand.supportEmail}`" class="block">
                <Button variant="outline" class="w-full" :disabled="loading">
                  {{
                    loading
                      ? t("marketing.download.checkingRelease")
                      : t("marketing.download.requestInstaller")
                  }}
                </Button>
              </a>
            </CardContent>
          </Card>
        </div>

        <p class="mt-5 text-center text-xs text-muted-foreground">
          {{ t("marketing.download.betaNotice") }}
        </p>

        <p class="mt-3 text-center text-xs text-muted-foreground">
          {{ t("marketing.download.troubleOpening") }}
          <a
            href="#panduan-instalasi"
            class="font-medium text-primary underline-offset-4 hover:underline"
            >{{ t("marketing.download.viewGuide") }}</a
          >
        </p>

        <InstallationGuide />
      </div>
    </section>
  </MarketingLayout>
</template>
