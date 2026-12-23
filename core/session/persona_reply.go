package session

import "strings"

// defaultPersonaErrorText 是人格没配兜底话术时的默认文案。
// 刻意不出现「服务」「系统」「错误」这类词——设备在用户眼里是个角色，不是控制台。
const defaultPersonaErrorText = "哎呀，我这边好像出了点小状况，你再说一次好吗？"

// personaErrorText 返回当前智能体配置的兜底话术，没配则用 fallback。
//
// 适用于「技术性失败」：LLM 调用失败、工具调用失败、媒体播放失败等——
// 这些场景用户不需要知道细节，只需要角色自然地接一句。
//
// 不适用于含具体操作指令的文案（设备绑定引导、额度不足、图片过大）：
// 那些话用户要照着做，换成角色口吻反而不知道该干嘛。
func personaErrorText(state *ClientState, fallback string) string {
	if state != nil {
		if text := strings.TrimSpace(state.DeviceConfig.CustomErrorMessage); text != "" {
			return text
		}
	}
	if fallback = strings.TrimSpace(fallback); fallback != "" {
		return fallback
	}
	return defaultPersonaErrorText
}
