<script setup lang="ts">
import { contactProfile, subjectGeneration } from '@/app/platform/quoteProjection';
import { useRouter } from 'vue-router';
import { AmNavDrawer, AmPageHeader, AmStatusBar } from '@/app/components/am';
import PromiseBookCard from '@/app/components/notebook/PromiseBookCard.vue';

const router = useRouter();
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div :key="subjectGeneration" class="page__body">
      <AmPageHeader title="她的小本本" eyebrow="陪伴 · 待办">
        <template #action>
          <button class="page__back" @click="router.back()">返回</button>
        </template>
      </AmPageHeader>
      <PromiseBookCard v-if="contactProfile()" />
      <p v-else role="status">请先选择账号和角色，再使用小本本。</p>
    </div>
    <AmNavDrawer />
  </div>
</template>
