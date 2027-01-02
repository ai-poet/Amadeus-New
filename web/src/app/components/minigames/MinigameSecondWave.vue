<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import CompanionReaction from '@/app/components/stage/CompanionReaction.vue';
import { randomId } from '@/app/platform/uuid';
import { AmButton } from '@/app/components/am';
import Alpha8Card from '@/app/components/alpha8/Alpha8Card.vue';
import Alpha8GameControls from '@/app/components/alpha8/Alpha8GameControls.vue';
import { subjectGeneration } from '@/app/platform/quoteProjection';
import type { GameUiPhase } from '@/app/services/alpha8/assetMap';
import {
  ADVENTURE_SCRIPTS,
  RPS_LABEL,
  TWENTY_Q_PUZZLES,
  askTwentyQQuestion,
  cancelAdventure,
  cancelRps,
  cancelTtt,
  cancelTwentyQ,
  chooseAdventureOption,
  createAdventureGame,
  createRpsGame,
  createGomokuGame,
  GOMOKU_SIZE,
  createTttGame,
  createTwentyQGame,
  getAdventureScript,
  getTwentyQPuzzle,
  guessTwentyQAnswer,
  loadMinigameStats,
  pauseAdventure,
  pauseRps,
  pauseTtt,
  pauseTwentyQ,
  playRpsRound,
  playBoardMove,
  resumeAdventure,
  resumeRps,
  resumeTtt,
  resumeTwentyQ,
  settleMinigameRound,
  type AdventureState,
  type RpsHand,
  type RpsState,
  type TttState,
  type TwentyQState,
} from '@/app/services/minigames';

/**
 * B2 小游戏第二弹 UI（离线、零模型调用、不靠数值）：
 * - 二十问 / 海龟汤（8 道本地题，点选或自由关键词提问，最多 20 问）
 * - 她主持的 1v1 小冒险（2 个原创短剧本，掷骰分支 + 现有表情）
 * - 井字棋 / 五子棋 / 猜拳（纯本地规则，仅开局与结算说一句）
 * - 集成 Alpha8 F 组通用玩法控件与 G 组书桌手札卡面（锁定仅公开条件）
 */
const props = defineProps<{
  replay?: string;
  initialBoard?: BoardKind;
  mode: 'twenty-q' | 'adventure' | 'board';
}>();

const stats = ref(loadMinigameStats());

const lastFirstClear = ref(false);

// 二十问状态
const tqState = ref<TwentyQState | null>(null);
const tqQuestionInput = ref('');
const tqGuessInput = ref('');

// 1v1 小冒险状态
const advScriptId = ref<string>(ADVENTURE_SCRIPTS[0].id);
const advState = ref<AdventureState | null>(null);

// 井字棋 / 猜拳子模式
type BoardKind = 'ttt' | 'gomoku' | 'rps';
const boardKind = ref<BoardKind>(props.initialBoard ?? 'ttt');
const tttState = ref<TttState | null>(null);
const rpsState = ref<RpsState | null>(null);

watch(subjectGeneration, () => {
  stats.value = loadMinigameStats();
  tqState.value = null;
  advState.value = null;
  tttState.value = null;
  rpsState.value = null;
  tqGuessInput.value = tqQuestionInput.value = '';
  lastFirstClear.value = false;
});

// 仅在从 playing 进入终局的那次操作结算，同毫秒重开也使用独立的活动 ID。
function settleOnce(game: 'twenty-q' | 'adventure' | BoardKind, unlockedItemId?: string) {
  const res = settleMinigameRound({ game, roundId: randomId(), unlockedItemId });
  stats.value = res.stats;
  lastFirstClear.value = res.firstClear;
}

// --- 二十问 ---
const tqPuzzle = computed(() => (tqState.value ? getTwentyQPuzzle(tqState.value.puzzleId) : null));
const tqPhase = computed<GameUiPhase>(() => {
  const s = tqState.value?.status;
  if (!s) return 'idle';
  if (s === 'playing') return 'playing';
  if (s === 'paused') return 'paused';
  return 'settled';
});

function startTwentyQ(puzzleId?: string) {
  lastFirstClear.value = false;
  tqQuestionInput.value = '';
  tqGuessInput.value = '';
  tqState.value = createTwentyQGame({ puzzleId });
}

function askPreset(presetId: string) {
  if (tqState.value?.status !== 'playing') return;
  tqState.value = askTwentyQQuestion(tqState.value, { presetId });
  if (tqState.value.status === 'exhausted') {
    settleOnce('twenty-q');
  }
}

function askCustom() {
  if (tqState.value?.status !== 'playing' || !tqQuestionInput.value.trim()) return;
  tqState.value = askTwentyQQuestion(tqState.value, { text: tqQuestionInput.value });
  tqQuestionInput.value = '';
  if (tqState.value.status === 'exhausted') {
    settleOnce('twenty-q');
  }
}

function submitGuess(guessText: string) {
  if (tqState.value?.status !== 'playing' || !guessText.trim()) return;
  const res = guessTwentyQAnswer(tqState.value, guessText);
  tqState.value = res.state;
  tqGuessInput.value = '';
  if (res.state.status === 'won') {
    settleOnce('twenty-q', res.state.puzzleId);
  } else if (res.state.status === 'exhausted') {
    settleOnce('twenty-q');
  }
}

// --- 1v1 小冒险 ---
const advScript = computed(() =>
  advState.value ? getAdventureScript(advState.value.scriptId) : getAdventureScript(advScriptId.value),
);
const advCurrentStep = computed(() =>
  advState.value && advState.value.status === 'playing'
    ? advScript.value.steps[advState.value.stepIndex] ?? null
    : null,
);
const advPhase = computed<GameUiPhase>(() => {
  const s = advState.value?.status;
  if (!s) return 'idle';
  if (s === 'playing') return 'playing';
  if (s === 'paused') return 'paused';
  return 'settled';
});

function startAdventure(scriptId = advScriptId.value) {
  lastFirstClear.value = false;
  advScriptId.value = scriptId;
  advState.value = createAdventureGame({ scriptId });
}

function pickAdventureChoice(choiceId: string) {
  if (advState.value?.status !== 'playing') return;
  advState.value = chooseAdventureOption(advState.value, choiceId);
  if (advState.value.status === 'completed') {
    settleOnce('adventure', advState.value.scriptId);
  }
}

// --- 井字棋、五子棋与猜拳 ---
const tttPhase = computed<GameUiPhase>(() => {
  const s = tttState.value?.status;
  if (!s) return 'idle';
  if (s === 'playing') return 'playing';
  if (s === 'paused') return 'paused';
  return 'settled';
});

const rpsPhase = computed<GameUiPhase>(() => {
  const s = rpsState.value?.status;
  if (!s) return 'idle';
  if (s === 'playing') return 'playing';
  if (s === 'paused') return 'paused';
  return 'settled';
});

function startTtt() {
  lastFirstClear.value = false;
  tttState.value = boardKind.value === 'gomoku' ? createGomokuGame() : createTttGame();
}

function tapCell(idx: number) {
  if (tttState.value?.status !== 'playing') return;
  tttState.value = playBoardMove(tttState.value, idx);
  if (
    tttState.value.status === 'player-win' ||
    tttState.value.status === 'bot-win' ||
    tttState.value.status === 'draw'
  ) {
    settleOnce(boardKind.value);
  }
}

function startRps() {
  lastFirstClear.value = false;
  rpsState.value = createRpsGame({ targetWins: 2 });
}

function throwHand(hand: RpsHand) {
  if (rpsState.value?.status !== 'playing') return;
  rpsState.value = playRpsRound(rpsState.value, hand);
  if (rpsState.value.status === 'player-win' || rpsState.value.status === 'bot-win') {
    settleOnce('rps');
  }
}

function selectBoard(kind: BoardKind) {
  if (kind === boardKind.value) return;
  boardKind.value = kind;
  tttState.value = null;
  rpsState.value = null;
}

if (props.replay) {
  if (props.mode === 'twenty-q') startTwentyQ(props.replay);
  else if (props.mode === 'adventure') startAdventure(props.replay);
  else if (props.replay === 'rps') { selectBoard('rps'); startRps(); }
  else { selectBoard(props.replay === 'gomoku' ? 'gomoku' : 'ttt'); startTtt(); }
}

const EMOTION_TAG: Record<string, string> = {
  normal: '平静',
  happy: '开心',
  surprised: '惊讶',
  thinking: '思索',
  blush: '微红',
};
</script>

<template>
  <div class="mg" data-testid="minigame-second-wave">
    <!-- ① 二十问 / 海龟汤 -->
    <template v-if="mode === 'twenty-q'">
      <div class="mg-head">
        <h2>二十问 / 轻松海龟汤</h2>
        <span class="mg-sub">本地规则判定 · 零网络与模型调用</span>
      </div>

      <CompanionReaction v-if="tqState && tqState.status !== 'paused'" :emotion="tqState.lastEmotion"
        :clip="tqState.status === 'won' && tqState.lastMotion !== 'think' ? tqState.lastMotion : null" />
      <Alpha8GameControls
        :phase="tqPhase"
        :score-text="tqState ? `${tqState.questionsAsked}/${tqState.maxQuestions}` : ''"
        start-label="随机出题"
        retry-label="换一题"
        :show-start="!tqState"
        :show-pause-resume="Boolean(tqState && (tqState.status === 'playing' || tqState.status === 'paused'))"
        :show-retry="Boolean(tqState && (tqState.status === 'won' || tqState.status === 'exhausted' || tqState.status === 'cancelled'))"
        @start="startTwentyQ()"
        @pause="tqState && (tqState = pauseTwentyQ(tqState))"
        @resume="tqState && (tqState = resumeTwentyQ(tqState))"
        @retry="startTwentyQ()"
      />

      <template v-if="!tqState">
        <p class="mg-desc">她想好一件小物或一则健康向海龟汤，你最多问 20 个是/否问题来锁定谜底。</p>
        <div class="mg-picks">
          <button
            v-for="p in TWENTY_Q_PUZZLES"
            :key="p.id"
            type="button"
            class="mg-chip"
            @click="startTwentyQ(p.id)"
          >
            {{ p.category }} · {{ p.title }}
            <span v-if="stats.solvedTwentyQIds.includes(p.id)">（已猜中）</span>
          </button>
        </div>
      </template>

      <template v-else-if="tqState.status === 'paused'">
        <p class="mg-reply">{{ tqState.lastReply }}</p>
      </template>

      <template v-else-if="tqState.status === 'playing' && tqPuzzle">
        <p class="mg-desc">{{ tqPuzzle.opening }}</p>
        <p v-if="tqState.lastReply !== tqPuzzle.opening" class="mg-reply" data-testid="tq-reply">
          <strong>她（{{ EMOTION_TAG[tqState.lastEmotion] }}）：</strong>{{ tqState.lastReply }}
        </p>

        <div class="mg-presets">
          <button
            v-for="q in tqPuzzle.presetQuestions"
            :key="q.id"
            type="button"
            class="mg-chip"
            :disabled="tqState.askedPresetIds.includes(q.id)"
            @click="askPreset(q.id)"
          >
            {{ q.text }}
          </button>
        </div>

        <form class="mg-form" @submit.prevent="askCustom">
          <input
            v-model="tqQuestionInput"
            type="text"
            class="mg-input"
            maxlength="80"
            placeholder="或自由输入一个是非问题（如：需要插电吗？）"
            aria-label="输入是非问题"
          />
          <AmButton size="sm" variant="outline" type="submit">提问</AmButton>
        </form>

        <div class="mg-guess-block">
          <span class="mg-label">直接猜谜底：</span>
          <div class="mg-presets">
            <button
              v-for="choice in tqState.choices"
              :key="choice"
              type="button"
              class="mg-chip mg-chip--guess"
              @click="submitGuess(choice)"
            >
              {{ choice }}
            </button>
          </div>
          <form class="mg-form" @submit.prevent="submitGuess(tqGuessInput)">
            <input
              v-model="tqGuessInput"
              type="text"
              class="mg-input"
              maxlength="40"
              placeholder="也可以自己写谜底"
              aria-label="输入猜测答案"
            />
            <AmButton size="sm" variant="primary" type="submit">猜这个</AmButton>
            <AmButton size="sm" variant="ghost" type="button" @click="tqState = cancelTwentyQ(tqState)">
              不猜了
            </AmButton>
          </form>
        </div>

        <ul v-if="tqState.logs.length" class="mg-logs">
          <li v-for="log in tqState.logs.slice(-5)" :key="log.turn">
            #{{ log.turn }} {{ log.question }} → {{ log.reply }}
          </li>
        </ul>
      </template>

      <template v-else>
        <Alpha8Card
          scene="minigame"
          :status="tqState.status === 'won' && lastFirstClear ? 'commemorative' : 'normal'"
          compact
          :title="tqState.status === 'won' ? '猜中谜底啦' : '本局温和收尾'"
          :summary="tqState.lastReply"
          :privacy-tag="`已问 ${tqState.questionsAsked} 问 · 本机已完成 ${stats.byGame['twenty-q']} 局`"
        />
      </template>
    </template>

    <!-- ② 1v1 掷骰小冒险 -->
    <template v-else-if="mode === 'adventure'">
      <div class="mg-head">
        <h2>她主持的 1v1 小冒险</h2>
        <span class="mg-sub">每步 3 个选择 · 掷 1d6 骰决定巧合走向 · 约 3–5 分钟</span>
      </div>

      <CompanionReaction v-if="advState && advState.status !== 'paused'" :emotion="advState.lastEmotion" />
      <Alpha8GameControls
        :phase="advPhase"
        :score-text="advState ? `${advState.stepIndex}/${advState.totalSteps}` : ''"
        start-label="开始冒险"
        retry-label="再玩一局"
        :show-start="!advState"
        :show-pause-resume="Boolean(advState && (advState.status === 'playing' || advState.status === 'paused'))"
        :show-retry="Boolean(advState && (advState.status === 'completed' || advState.status === 'cancelled'))"
        @start="startAdventure()"
        @pause="advState && (advState = pauseAdventure(advState))"
        @resume="advState && (advState = resumeAdventure(advState))"
        @retry="startAdventure()"
      />

      <template v-if="!advState">
        <div class="mg-script-list">
          <button
            v-for="s in ADVENTURE_SCRIPTS"
            :key="s.id"
            type="button"
            class="mg-script"
            :class="{ 'mg-script--active': advScriptId === s.id }"
            @click="startAdventure(s.id)"
          >
            <strong>{{ s.title }}</strong>
            <span>{{ s.subtitle }}</span>
            <small v-if="stats.completedAdventureIds.includes(s.id)">已走完过这则短剧本</small>
          </button>
        </div>
      </template>

      <template v-else-if="advState.status === 'paused'">
        <p class="mg-reply">冒险进度已暂停在当前节点，点击「继续」接着往前走。</p>
      </template>

      <template v-else-if="advState.status === 'playing' && advCurrentStep">
        <p class="mg-reply" data-testid="adv-narrative">
          <strong>她（{{ EMOTION_TAG[advState.lastEmotion] }}）：</strong>{{ advState.lastNarrative }}
          <span v-if="advState.lastRoll !== null" class="mg-roll num">（上一骰：{{ advState.lastRoll }} 点）</span>
        </p>
        <h3 class="mg-step-title">{{ advCurrentStep.title }}</h3>
        <p class="mg-desc">{{ advCurrentStep.prompt }}</p>
        <div class="mg-adv-choices">
          <button
            v-for="c in advCurrentStep.choices"
            :key="c.id"
            type="button"
            class="mg-choice-btn"
            @click="pickAdventureChoice(c.id)"
          >
            <span>{{ c.label }}</span>
            <small>{{ c.tag }} · 掷骰 ≥{{ c.diceThreshold }} 顺风</small>
          </button>
        </div>
        <AmButton size="sm" variant="ghost" @click="advState = cancelAdventure(advState)">收起本局</AmButton>
      </template>

      <template v-else>
        <Alpha8Card
          scene="minigame"
          :status="advState.status === 'completed' && lastFirstClear ? 'commemorative' : 'normal'"
          compact
          :title="advState.endingTitle || '冒险已收起'"
          :summary="(advState.lastRoll ? '最后一骰 ' + advState.lastRoll + ' 点。' : '') + advState.lastNarrative"
          :privacy-tag="`本机已完成 ${stats.byGame.adventure} 局冒险`"
        />
      </template>
    </template>

    <!-- ③ 本地井字棋、五子棋与猜拳 -->
    <template v-else>
      <div class="mg-head">
        <h2>井字棋、五子棋与猜拳</h2>
        <div class="mg-subtabs" role="group" aria-label="对局类型">
          <button v-for="kind in (['ttt', 'gomoku', 'rps'] as const)" :key="kind"
            type="button" :aria-pressed="boardKind === kind" class="mg-subtab"
            :class="{ 'mg-subtab--active': boardKind === kind }" @click="selectBoard(kind)">
            {{ { ttt: '井字棋', gomoku: '五子棋', rps: '猜拳' }[kind] }}
          </button>
        </div>
      </div>

      <!-- 井字棋 -->
      <template v-if="boardKind !== 'rps'">
        <Alpha8GameControls
          :phase="tttPhase"
          :score-text="tttState ? `${tttState.moves}步` : ''"
          start-label="开一盘"
          retry-label="再来一盘"
          :show-start="!tttState"
          :show-pause-resume="Boolean(tttState && (tttState.status === 'playing' || tttState.status === 'paused'))"
          :show-retry="Boolean(tttState && tttState.status !== 'playing' && tttState.status !== 'paused')"
          @start="startTtt()"
          @pause="tttState && (tttState = pauseTtt(tttState))"
          @resume="tttState && (tttState = resumeTtt(tttState))"
          @retry="startTtt()"
        />
        <p v-if="!tttState" class="mg-desc">{{ boardKind === 'ttt' ? '3×3 井字棋，你执 X、她执 O。' : '11×11 自由五子棋，黑先白后，连成五子或更多即胜。可滑动查看棋盘。' }}</p>
        <template v-else>
          <p v-if="tttState.line" class="mg-reply" data-testid="ttt-line">{{ tttState.line }}</p>
          <div class="ttt-grid" role="group" :class="{ gomoku: boardKind === 'gomoku' }"
            :aria-label="boardKind === 'ttt' ? '井字棋棋盘' : '五子棋棋盘'">
            <button
              v-for="(cell, idx) in tttState.board"
              :key="idx"
              type="button"
              class="ttt-cell num"
              :class="{ 'ttt-cell--win': tttState.winLine?.includes(idx) }"
              :disabled="tttState.status !== 'playing' || cell !== ''"
              :aria-label="boardKind === 'ttt' ? '第' + (idx + 1) + '格' + (cell || '空')
                : (Math.floor(idx / GOMOKU_SIZE) + 1) + '行' + (idx % GOMOKU_SIZE + 1) + '列' + (cell === 'X' ? '黑' : cell === 'O' ? '白' : '空')"
              @click="tapCell(idx)"
            >
              {{ boardKind === 'ttt' ? cell : cell === 'X' ? '●' : cell === 'O' ? '○' : '' }}
            </button>
          </div>
          <AmButton
            v-if="tttState.status === 'playing' || tttState.status === 'paused'"
            size="sm"
            variant="ghost"
            @click="tttState = cancelTtt(tttState)"
          >
            不下了
          </AmButton>
        </template>
      </template>

      <!-- 猜拳 -->
      <template v-else>
        <Alpha8GameControls
          :phase="rpsPhase"
          :score-text="rpsState ? `${rpsState.playerWins}:${rpsState.botWins}` : ''"
          start-label="开始猜拳"
          retry-label="再来一局"
          :show-start="!rpsState"
          :show-pause-resume="Boolean(rpsState && (rpsState.status === 'playing' || rpsState.status === 'paused'))"
          :show-retry="Boolean(rpsState && rpsState.status !== 'playing' && rpsState.status !== 'paused')"
          @start="startRps()"
          @pause="rpsState && (rpsState = pauseRps(rpsState))"
          @resume="rpsState && (rpsState = resumeRps(rpsState))"
          @retry="startRps()"
        />
        <p v-if="!rpsState" class="mg-desc">三局两胜离线猜拳，只在开局与结算说话，不耗 token。</p>
        <template v-else>
          <p v-if="rpsState.line" class="mg-reply" data-testid="rps-line">{{ rpsState.line }}</p>
          <div v-if="rpsState.status === 'playing'" class="mg-presets">
            <button
              v-for="hand in (['rock', 'scissors', 'paper'] as RpsHand[])"
              :key="hand"
              type="button"
              class="mg-chip mg-chip--guess"
              @click="throwHand(hand)"
            >
              出{{ RPS_LABEL[hand] }}
            </button>
            <AmButton size="sm" variant="ghost" @click="rpsState = cancelRps(rpsState)">收起</AmButton>
          </div>
          <ul v-if="rpsState.rounds.length" class="mg-logs">
            <li v-for="r in rpsState.rounds" :key="r.round">
              第 {{ r.round }} 轮：你出{{ RPS_LABEL[r.player] }} · 她出{{ RPS_LABEL[r.bot] }}
              （{{ r.outcome === 'win' ? '你赢' : r.outcome === 'lose' ? '她赢' : '平局' }}）
            </li>
          </ul>
        </template>
      </template>
    </template>

    <!-- G 组战绩/挑战卡：未达成仅显示公开解锁条件，不造金币/好感 -->
    <div class="mg-gallery">
      <Alpha8Card
        scene="record"
        :status="stats.completedRounds > 0 ? (stats.completedRounds >= 3 ? 'commemorative' : 'normal') : 'locked'"
        compact
        public-unlock-condition="完成任意 1 局第二弹小游戏后点亮战绩卡"
        :title="`离线陪伴局数：${stats.completedRounds} 局`"
        :summary="`二十问 ${stats.byGame['twenty-q']} 局 · 1v1 冒险 ${stats.byGame.adventure} 局 · 井字棋 ${stats.byGame.ttt} 局 · 五子棋 ${stats.byGame.gomoku} 局 · 猜拳 ${stats.byGame.rps} 局`"
        privacy-tag="仅存本机 · 无排行无数值"
      />
    </div>
  </div>
</template>

<style scoped>
.mg {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.mg-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.mg-head h2 {
  margin: 0;
  font-size: 18px;
  color: var(--text-hi);
}
.mg-sub {
  font-size: 12px;
  color: var(--text-2);
}
.mg-desc {
  margin: 0;
  font-size: 13.5px;
  line-height: 1.65;
  color: var(--text-2);
}
.mg-reply {
  margin: 0;
  padding: 10px 12px;
  border-radius: 10px;
  border: 1px solid var(--line-gold);
  background: rgba(255, 215, 0, 0.06);
  font-size: 13.5px;
  line-height: 1.6;
  color: var(--text-hi);
}
.mg-roll {
  color: var(--gold);
  font-size: 12px;
}
.mg-picks,
.mg-presets {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.mg-chip {
  min-height: 44px;
  padding: 6px 12px;
  border: 1px solid var(--line);
  border-radius: 10px;
  background: var(--bg);
  color: var(--text);
  font-size: 13px;
  text-align: left;
  cursor: pointer;
}
.mg-chip--guess {
  border-color: var(--line-gold);
  color: var(--gold);
}
.mg-chip:disabled {
  opacity: 0.45;
  cursor: default;
}
.mg-form {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.mg-input {
  flex: 1 1 180px;
  min-height: 44px;
  padding: 8px 12px;
  border: 1px solid var(--line);
  border-radius: 10px;
  background: var(--bg);
  color: var(--text-hi);
  font-size: 14px;
}
.mg-guess-block {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--line);
}
.mg-label {
  font-size: 12px;
  color: var(--text-2);
}
.mg-logs {
  margin: 0;
  padding-left: 18px;
  font-size: 12px;
  line-height: 1.6;
  color: var(--text-2);
}
.mg-script-list {
  display: grid;
  gap: 10px;
}
.mg-script {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
  min-height: 54px;
  padding: 12px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--bg);
  color: var(--text-hi);
  text-align: left;
  cursor: pointer;
}
.mg-script--active {
  border-color: var(--gold);
}
.mg-script span,
.mg-script small {
  font-size: 12px;
  color: var(--text-2);
}
.mg-step-title {
  margin: 4px 0 0;
  font-size: 15px;
  color: var(--gold);
}
.mg-adv-choices {
  display: grid;
  gap: 8px;
}
.mg-choice-btn {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
  min-height: 50px;
  padding: 10px 14px;
  border: 1px solid var(--line);
  border-radius: 10px;
  background: var(--bg);
  color: var(--text-hi);
  font-size: 14px;
  text-align: left;
  cursor: pointer;
}
.mg-choice-btn small {
  font-size: 11.5px;
  color: var(--gold-dim);
}
.mg-subtabs {
  display: flex;
  gap: 6px;
}
.mg-subtab {
  min-height: 44px;
  padding: 4px 12px;
  border-radius: 999px;
  border: 1px solid var(--line);
  background: transparent;
  color: var(--text-2);
  font-size: 12.5px;
  cursor: pointer;
}
.mg-subtab--active {
  border-color: var(--gold);
  color: var(--gold);
}
.ttt-grid {
  display: grid;
  grid-template-columns: repeat(3, 72px);
  gap: 8px;
  justify-content: center;
  margin: 8px 0;
}
.ttt-cell {
  width: 72px;
  height: 72px;
  border-radius: 12px;
  border: 1px solid var(--line-gold);
  background: var(--bg);
  color: var(--text-hi);
  font-size: 24px;
  font-weight: 700;
  cursor: pointer;
}
.mg :deep(.btn) { min-height: 44px; }
.gomoku { grid-template-columns: repeat(11, 44px); justify-content: start; gap: 1px; max-height: 54dvh; overflow: auto; }
.gomoku .ttt-cell { width: 44px; height: 44px; border-radius: 2px; background: #e8c68c; color: #1b1712; }
.gomoku .ttt-cell--win { background: #fff0b7; }
.ttt-cell--win {
  border-color: var(--gold);
  background: rgba(255, 215, 0, 0.16);
  color: var(--gold);
}
.mg-gallery {
  margin-top: 6px;
}
</style>
