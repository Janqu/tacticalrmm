<template>
  <div class="fixed-center text-center">
    <p class="text-faded">
      Sorry, nothing here...
      <strong>(404)</strong>
    </p>
    <UiButton variant="secondary" style="width: 200px" @click="$router.push('/')">Go back</UiButton>
  </div>
</template>

<script>import UiButton from "@/components/ui/Button.vue";

export default {
  components: {
    UiButton,
  },
  name: "NotFound",
};
</script>
