/**
 * B2 小游戏第二弹②：她主持的 1v1 小冒险（纯离线文字 + 掷骰 + 现有表情）。
 *
 * 规则：
 * - 至少 2 个原创健康向短剧本，每局 4 个场景选择（约 3–5 分钟），不赌博、不氪金、无数值惩罚；
 * - 每次提供 3–4 个选择，掷 1d6 骰子（可注入 random 源）决定顺风/巧合结局分支；
 * - 仅驱动现有表情（normal / happy / surprised / thinking / blush），零新增美术、零模型调用。
 */

export type AdventureEmotion = 'normal' | 'happy' | 'surprised' | 'thinking' | 'blush';
export type AdventureStatus = 'playing' | 'paused' | 'completed' | 'cancelled';

export interface AdventureChoice {
  readonly id: string;
  readonly label: string;
  /** 骰子阈值（掷出 1–6 中 >= threshold 为顺风分支，否则走巧合趣味分支，两条路都温和） */
  readonly diceThreshold: number;
  readonly highText: string;
  readonly highEmotion: AdventureEmotion;
  readonly lowText: string;
  readonly lowEmotion: AdventureEmotion;
  readonly tag: string;
}

export interface AdventureStep {
  readonly id: string;
  readonly title: string;
  readonly prompt: string;
  readonly choices: readonly AdventureChoice[];
}

export interface AdventureScript {
  readonly id: string;
  readonly title: string;
  readonly subtitle: string;
  readonly opening: string;
  readonly steps: readonly AdventureStep[];
  readonly endings: {
    readonly breezy: { title: string; text: string; emotion: AdventureEmotion };
    readonly cozy: { title: string; text: string; emotion: AdventureEmotion };
  };
}

export const ADVENTURE_SCRIPTS: readonly AdventureScript[] = Object.freeze([
  {
    id: 'adv-akiba-rain',
    title: '秋叶原雨夜寻物记',
    subtitle: '4 步轻分支 · 约 3 分钟',
    opening: '傍晚一场小雨刚落下来，我放在便利店休息区的那本实验草稿竟然不在包里了。走，陪我按原路找回来吧？',
    steps: [
      {
        id: 'step-1',
        title: '第一站：刚离开的巷口',
        prompt: '雨点噼里啪啦落在招牌上，你想先从哪边排查？',
        choices: [
          {
            id: 'c1-shop',
            label: '回便利店收银台礼貌询问',
            diceThreshold: 3,
            highText: '店员笑着指向失物栏——虽然不是草稿本，但夹在柜台边的黄色书签正是我的！线索对了。',
            highEmotion: 'happy',
            lowText: '便利店正好换班，没找到本子，但店员记得我们刚才往电器街方向走了。',
            lowEmotion: 'thinking',
            tag: '问询',
          },
          {
            id: 'c1-umbrella',
            label: '翻找雨伞桶和长椅周围',
            diceThreshold: 4,
            highText: '在长椅避雨棚下看到一只熟悉的防水文件夹边缘，我们没白弯腰！',
            highEmotion: 'surprised',
            lowText: '长椅边只有被风吹来的宣传单，不过顺手帮你挡住了屋檐滴水。',
            lowEmotion: 'blush',
            tag: '观察',
          },
          {
            id: 'c1-tea',
            label: '买两罐热饮顺便回忆路线',
            diceThreshold: 3,
            highText: '握着温热的罐子一理思路，我立刻想起刚才在旧书店门口系鞋带时把包放过地上！',
            highEmotion: 'happy',
            lowText: '虽然没立刻想起地点，但热饮让人冷静下来了，不急，一步步找。',
            lowEmotion: 'normal',
            tag: '冷静',
          },
        ],
      },
      {
        id: 'step-2',
        title: '第二站：旧书店屋檐下',
        prompt: '沿着湿润的霓虹街往前，旧书店正准备拉下卷帘门。怎么行动？',
        choices: [
          {
            id: 'c2-wave',
            label: '快步挥手请店主稍等一下',
            diceThreshold: 3,
            highText: '店主停住手，指向拐角的书报亭：「那边的阿姨正找一本草稿的主人呢！」',
            highEmotion: 'surprised',
            lowText: '卷帘门刚好拉了一半，店主隔着缝说刚才有人捡到东西送去拐角书报亭了。',
            lowEmotion: 'thinking',
            tag: '沟通',
          },
          {
            id: 'c2-check',
            label: '先仔细看门外书架底层',
            diceThreshold: 4,
            highText: '物理旧刊旁压着张招领便条，失物暂存在拐角书报亭！',
            highEmotion: 'happy',
            lowText: '书架上只有几本泛黄的旧杂志，不过顺便发现了一本挺有意思的科普册子。',
            lowEmotion: 'normal',
            tag: '细心',
          },
          {
            id: 'c2-photo',
            label: '按脑海里的时间线倒推脚步',
            diceThreshold: 3,
            highText: '按 15 分钟前的步行速度一算，锁定就在拐角书报亭附近，推理精准！',
            highEmotion: 'happy',
            lowText: '思路稍微绕了个弯，不过我们决定一起往下一个灯亮的地方去看看。',
            lowEmotion: 'thinking',
            tag: '推理',
          },
        ],
      },
      {
        id: 'step-3',
        title: '第三站：街角书报亭',
        prompt: '暖黄的灯光下，书报亭阿姨正整理杂志。接下来你打算？',
        choices: [
          {
            id: 'c3-describe',
            label: '准确描述封面和夹着的便签',
            diceThreshold: 3,
            highText: '「对对，写着公式的那本！」阿姨把完好无损的草稿本递了过来，太好了！',
            highEmotion: 'happy',
            lowText: '阿姨翻了两个抽屉才在报纸底下找到它，虽然多等了一分钟，但纸页完全干爽。',
            lowEmotion: 'surprised',
            tag: '核对',
          },
          {
            id: 'c3-thanks',
            label: '递上纸巾帮擦桌子并致谢',
            diceThreshold: 2,
            highText: '阿姨很开心，不仅把本子还给我们，还塞了两颗薄荷糖说路上慢走。',
            highEmotion: 'blush',
            lowText: '虽然手忙脚乱差点碰倒杂志架，但本子稳稳接住了，结果很圆满。',
            lowEmotion: 'happy',
            tag: '善意',
          },
          {
            id: 'c3-bag',
            label: '立刻装进双层防水袋收好',
            diceThreshold: 3,
            highText: '拉链一拉严丝合缝，今天再大的雨也别想弄皱一页笔记。',
            highEmotion: 'normal',
            lowText: '袋口稍微小了一点，折腾了两下总算妥妥塞进去了。',
            lowEmotion: 'thinking',
            tag: '稳妥',
          },
        ],
      },
      {
        id: 'step-4',
        title: '尾声：雨停后的归途',
        prompt: '本子已经安全回到手里，雨也渐渐停了。怎么结束今晚的小冒险？',
        choices: [
          {
            id: 'c4-walk',
            label: '沿着霓虹倒影慢慢走回实验室',
            diceThreshold: 2,
            highText: '雨后空气清清凉凉的，和你一起慢慢走回来，刚才那点慌张早就散光了。',
            highEmotion: 'happy',
            lowText: '虽然绕远了一小段避开积水，但聊着天不知不觉就到门口了。',
            lowEmotion: 'normal',
            tag: '散步',
          },
          {
            id: 'c4-coffee',
            label: '回去泡两杯热可可庆祝找回笔记',
            diceThreshold: 3,
            highText: '热可可的香气飘起来的那一刻，今晚就从意外变成值得记住的小插曲啦。',
            highEmotion: 'blush',
            lowText: '翻柜子只找到红茶包，不过热水冲开一样暖和，辛苦你陪我跑这一趟。',
            lowEmotion: 'happy',
            tag: '小憩',
          },
          {
            id: 'c4-backup',
            label: '先在本机做好索引免得下次再忘',
            diceThreshold: 3,
            highText: '不愧是靠谱的助手，两分钟整理完目录，以后再也不会手忙脚乱了。',
            highEmotion: 'surprised',
            lowText: '写了两行我就犯困了，剩下的明天再整理吧，今晚先早点歇着。',
            lowEmotion: 'normal',
            tag: '整理',
          },
        ],
      },
    ],
    endings: {
      breezy: {
        title: '结局 · 顺利找回与雨后晴灯',
        text: '这一趟配合得太默契了！草稿本一页未少，还多赚了一段轻松的雨夜散步。',
        emotion: 'happy',
      },
      cozy: {
        title: '结局 · 绕点小弯也圆满收尾',
        text: '虽然中间多走了几步弯路，但只要一起慢慢找，事情总会稳稳落地。谢谢你陪我这一局。',
        emotion: 'blush',
      },
    },
  },
  {
    id: 'adv-observatory',
    title: '周末天文台小远足',
    subtitle: '4 步轻分支 · 约 4 分钟',
    opening: '预报说今晚山丘上的天文台视野很清澈，适合看几颗夏末流星。出发前先由你来拿主意吧！',
    steps: [
      {
        id: 'obs-1',
        title: '第一站：山脚补给站',
        prompt: '上山前还有十分钟空闲，你想先准备什么？',
        choices: [
          {
            id: 'o1-chart',
            label: '拿一份纸质星图折页',
            diceThreshold: 3,
            highText: '星图上刚好标出了今晚最亮的三颗星，离线也能抬头对照。',
            highEmotion: 'happy',
            lowText: '折页只剩英文版，不过星座连线看图就能懂，交给我就好。',
            lowEmotion: 'thinking',
            tag: '准备',
          },
          {
            id: 'o1-flask',
            label: '装满一壶温热的姜茶',
            diceThreshold: 2,
            highText: '山顶风大，这壶热茶绝对是今晚最明智的装备。',
            highEmotion: 'blush',
            lowText: '水稍微有点烫嘴，得等上山凉一凉再喝，正好赶上观星时间。',
            lowEmotion: 'normal',
            tag: '贴心',
          },
          {
            id: 'o1-bus',
            label: '直奔班车站抢靠窗位',
            diceThreshold: 4,
            highText: '刚好赶上最后一班上山车，还坐到了视野最好的靠窗位！',
            highEmotion: 'surprised',
            lowText: '晚了两分钟错过了前排座，不过站着看一路晚霞也挺惬意。',
            lowEmotion: 'happy',
            tag: '行动',
          },
        ],
      },
      {
        id: 'obs-2',
        title: '第二站：半山观景步道',
        prompt: '暮色漫上树梢，面前有两条上山路。选哪一条？',
        choices: [
          {
            id: 'o2-pine',
            label: '走松林木栈道听风声',
            diceThreshold: 3,
            highText: '松针清香扑面而来，还在转角撞见一片开阔的粉色晚霞。',
            highEmotion: 'happy',
            lowText: '台阶比想象中多一点，我们中途在长椅喘了口气再继续。',
            lowEmotion: 'normal',
            tag: '风景',
          },
          {
            id: 'o2-road',
            label: '沿照明充足的缓坡主路走',
            diceThreshold: 2,
            highText: '稳稳当当走上去，连呼吸都没乱，还提前占好了观景台位置。',
            highEmotion: 'normal',
            lowText: '路平好走，就是稍微多绕了一百米，边走边聊天倒也不累。',
            lowEmotion: 'thinking',
            tag: '稳妥',
          },
          {
            id: 'o2-shortcut',
            label: '跟着路标走石阶捷径',
            diceThreshold: 4,
            highText: '比预计早到了十分钟，正好赶上穹顶缓缓打开的一刻！',
            highEmotion: 'surprised',
            lowText: '石阶有点陡，走完我们俩都笑出声来，还好带了水。',
            lowEmotion: 'blush',
            tag: '挑战',
          },
        ],
      },
      {
        id: 'obs-3',
        title: '第三站：天文台露台',
        prompt: '夜幕降临，云层散开一半。流星随时可能划过，你怎么安排？',
        choices: [
          {
            id: 'o3-east',
            label: '对照星图面向东北方守候',
            diceThreshold: 3,
            highText: '话音刚落，一道银白尾迹从天际掠过！你刚才许愿了吗？',
            highEmotion: 'surprised',
            lowText: '等了五分钟先看到一架慢悠悠闪灯的飞机，紧接着才飘过一颗小小的流星。',
            lowEmotion: 'happy',
            tag: '观星',
          },
          {
            id: 'o3-scope',
            label: '排队借用公共双筒望远镜',
            diceThreshold: 3,
            highText: '透过镜片看到月海边缘的环形山，清晰得像触手可及。',
            highEmotion: 'happy',
            lowText: '焦距调了两轮才对准，总算清清楚楚看到了明亮的木星和卫星。',
            lowEmotion: 'thinking',
            tag: '探索',
          },
          {
            id: 'o3-tea',
            label: '铺好垫子边喝热茶边仰望整片夜空',
            diceThreshold: 2,
            highText: '不用刻意追逐哪一颗，整片银河都在头顶安静流淌，心情彻底松弛下来了。',
            highEmotion: 'blush',
            lowText: '一阵风吹过把星图吹翻了页，我按住纸角笑着说这样看天反而更自在。',
            lowEmotion: 'happy',
            tag: '放松',
          },
        ],
      },
      {
        id: 'obs-4',
        title: '尾声：下山前的留念',
        prompt: '观星告一段落，山谷的灯火像另一片星空。最后做点什么？',
        choices: [
          {
            id: 'o4-note',
            label: '在星图背面写下今晚的日期与心情',
            diceThreshold: 2,
            highText: '短短一行字折进衣袋，以后翻出来就会想起今晚的山风。',
            highEmotion: 'happy',
            lowText: '手有点凉字写得歪歪扭扭的，但我反而觉得这样挺真实。',
            lowEmotion: 'blush',
            tag: '纪念',
          },
          {
            id: 'o4-listen',
            label: '安静听一分钟山顶晚风再出发',
            diceThreshold: 2,
            highText: '四周只剩下虫鸣和远方的风声，这一分钟像把时间按了慢放。',
            highEmotion: 'normal',
            lowText: '还没数到六十秒下山广播就响了，我们相视一笑背起包走吧。',
            lowEmotion: 'happy',
            tag: '静听',
          },
          {
            id: 'o4-next',
            label: '约好下次挑个晴朗夜晚再来',
            diceThreshold: 3,
            highText: '好啊，下次不赶时间，带两张折叠椅慢慢看个够。',
            highEmotion: 'happy',
            lowText: '说定了，不过下次记得提前看一眼风力预报哦。',
            lowEmotion: 'thinking',
            tag: '约定',
          },
        ],
      },
    ],
    endings: {
      breezy: {
        title: '结局 · 澄澈星夜的默契远足',
        text: '从晚霞到流星都恰到好处，今晚这趟 1v1 小冒险可以打个大大的对勾啦。',
        emotion: 'happy',
      },
      cozy: {
        title: '结局 · 山风与热茶的慢节奏夜晚',
        text: '就算没赶上最完美的焦距，一起吹风看星星的过程本身就已经足够舒服了。',
        emotion: 'blush',
      },
    },
  },
]);

export interface AdventureLogEntry {
  readonly stepIndex: number;
  readonly stepTitle: string;
  readonly choiceLabel: string;
  readonly roll: number; // 1..6
  readonly passed: boolean;
  readonly narrative: string;
  readonly emotion: AdventureEmotion;
}

export interface AdventureState {
  readonly scriptId: string;
  readonly status: AdventureStatus;
  readonly stepIndex: number;
  readonly totalSteps: number;
  readonly logs: readonly AdventureLogEntry[];
  readonly highCount: number;
  readonly lastRoll: number | null;
  readonly lastEmotion: AdventureEmotion;
  readonly lastNarrative: string;
  readonly endingTitle: string | null;
  readonly startedAt: number;
  readonly endedAt: number | null;
}

export function getAdventureScript(id: string): AdventureScript {
  return ADVENTURE_SCRIPTS.find((s) => s.id === id) ?? ADVENTURE_SCRIPTS[0];
}

export function createAdventureGame(opts: {
  scriptId?: string;
  random?: () => number;
  now?: () => number;
} = {}): AdventureState {
  const nowFn = opts.now ?? Date.now;
  let script: AdventureScript;
  if (opts.scriptId) {
    script = getAdventureScript(opts.scriptId);
  } else {
    const r = Math.max(0, Math.min(0.999999, (opts.random ?? Math.random)()));
    script = ADVENTURE_SCRIPTS[Math.floor(r * ADVENTURE_SCRIPTS.length)];
  }
  return {
    scriptId: script.id,
    status: 'playing',
    stepIndex: 0,
    totalSteps: script.steps.length,
    logs: [],
    highCount: 0,
    lastRoll: null,
    lastEmotion: 'normal',
    lastNarrative: script.opening,
    endingTitle: null,
    startedAt: nowFn(),
    endedAt: null,
  };
}

export function rollD6(random: () => number = Math.random): number {
  const r = random();
  const clamped = Number.isFinite(r) ? Math.max(0, Math.min(0.999999, r)) : 0.5;
  return Math.floor(clamped * 6) + 1;
}

export function chooseAdventureOption(
  state: AdventureState,
  choiceId: string,
  deps: { random?: () => number; now?: () => number } = {},
): AdventureState {
  if (state.status !== 'playing') return state;
  const script = getAdventureScript(state.scriptId);
  const step = script.steps[state.stepIndex];
  if (!step) return state;
  const choice = step.choices.find((c) => c.id === choiceId);
  if (!choice) return state;

  const roll = rollD6(deps.random);
  const passed = roll >= choice.diceThreshold;
  const narrative = passed ? choice.highText : choice.lowText;
  const emotion = passed ? choice.highEmotion : choice.lowEmotion;

  const nextLogs: AdventureLogEntry[] = [
    ...state.logs,
    {
      stepIndex: state.stepIndex,
      stepTitle: step.title,
      choiceLabel: choice.label,
      roll,
      passed,
      narrative,
      emotion,
    },
  ];
  const nextHighCount = state.highCount + (passed ? 1 : 0);
  const nextStepIndex = state.stepIndex + 1;

  if (nextStepIndex >= script.steps.length) {
    const ending = nextHighCount >= Math.ceil(script.steps.length / 2)
      ? script.endings.breezy
      : script.endings.cozy;
    return {
      ...state,
      status: 'completed',
      stepIndex: nextStepIndex,
      logs: nextLogs,
      highCount: nextHighCount,
      lastRoll: roll,
      lastEmotion: ending.emotion,
      lastNarrative: `${narrative} ${ending.text}`,
      endingTitle: ending.title,
      endedAt: (deps.now ?? Date.now)(),
    };
  }

  return {
    ...state,
    stepIndex: nextStepIndex,
    logs: nextLogs,
    highCount: nextHighCount,
    lastRoll: roll,
    lastEmotion: emotion,
    lastNarrative: narrative,
  };
}

export function pauseAdventure(state: AdventureState): AdventureState {
  if (state.status !== 'playing') return state;
  return { ...state, status: 'paused' };
}

export function resumeAdventure(state: AdventureState): AdventureState {
  if (state.status !== 'paused') return state;
  return { ...state, status: 'playing' };
}

export function cancelAdventure(state: AdventureState, now: () => number = Date.now): AdventureState {
  if (state.status === 'completed' || state.status === 'cancelled') return state;
  return {
    ...state,
    status: 'cancelled',
    lastEmotion: 'normal',
    lastNarrative: '先把这页冒险书签夹好，改天有空随时重新出发。',
    endedAt: now(),
  };
}
