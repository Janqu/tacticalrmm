<script setup lang="ts">
import { computed } from "vue";
import { ChevronLeft, ChevronRight, ChevronsLeft, ChevronsRight } from "lucide-vue-next";
import Button from "@/components/ui/Button.vue";

interface Props {
  page: number;
  max: number;
  siblingCount?: number;
}

const props = withDefaults(defineProps<Props>(), { siblingCount: 1 });

const emit = defineEmits<{
  "update:page": [value: number];
}>();

const DOTS = "dots";

const pages = computed<(number | "dots")[]>(() => {
  const total = Math.max(1, props.max);
  const current = Math.min(Math.max(1, props.page), total);
  const totalNumbers = props.siblingCount * 2 + 3;
  const totalBlocks = totalNumbers + 2;

  if (total <= totalBlocks) {
    return Array.from({ length: total }, (_, i) => i + 1);
  }

  const leftSibling = Math.max(current - props.siblingCount, 1);
  const rightSibling = Math.min(current + props.siblingCount, total);

  const showLeftDots = leftSibling > 2;
  const showRightDots = rightSibling < total - 1;

  if (!showLeftDots && showRightDots) {
    return Array.from({ length: totalNumbers }, (_, i) => i + 1).concat([DOTS, total]);
  }
  if (showLeftDots && !showRightDots) {
    return [1, DOTS].concat(
      Array.from({ length: totalNumbers }, (_, i) => total - totalNumbers + i + 1),
    );
  }
  return [1, DOTS, ...range(leftSibling, rightSibling), DOTS, total];
});

function range(start: number, end: number) {
  return Array.from({ length: end - start + 1 }, (_, i) => start + i);
}

function go(p: number) {
  if (p < 1 || p > props.max || p === props.page) return;
  emit("update:page", p);
}
</script>

<template>
  <nav
    aria-label="pagination"
    class="flex items-center gap-1"
  >
    <Button
      variant="outline"
      size="icon"
      :disabled="page <= 1"
      aria-label="Erste Seite"
      @click="go(1)"
    >
      <ChevronsLeft class="h-4 w-4" />
    </Button>
    <Button
      variant="outline"
      size="icon"
      :disabled="page <= 1"
      aria-label="Vorherige Seite"
      @click="go(page - 1)"
    >
      <ChevronLeft class="h-4 w-4" />
    </Button>

    <template v-for="(p, i) in pages" :key="i">
      <span
        v-if="p === 'dots'"
        class="flex h-9 w-9 items-center justify-center text-muted-foreground"
      >
        …
      </span>
      <Button
        v-else
        :variant="p === page ? 'default' : 'outline'"
        size="icon"
        :aria-current="p === page ? 'page' : undefined"
        :aria-label="`Seite ${p}`"
        @click="go(p)"
      >
        {{ p }}
      </Button>
    </template>

    <Button
      variant="outline"
      size="icon"
      :disabled="page >= max"
      aria-label="Nächste Seite"
      @click="go(page + 1)"
    >
      <ChevronRight class="h-4 w-4" />
    </Button>
    <Button
      variant="outline"
      size="icon"
      :disabled="page >= max"
      aria-label="Letzte Seite"
      @click="go(max)"
    >
      <ChevronsRight class="h-4 w-4" />
    </Button>
  </nav>
</template>