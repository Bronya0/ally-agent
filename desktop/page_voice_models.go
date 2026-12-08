// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/locales"
	"fmt"
	"strings"
	"time"

	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *desktop) voiceModelsSection() {
	a.ensureVoiceModels()
	s := a.voiceModels
	query := strings.ToLower(strings.TrimSpace(a.modelSearch))
	count := 0

	for i, m := range s.models {
		if query != "" && !strings.Contains(strings.ToLower(m.Name+" "+m.Provider+" "+m.Endpoint+" "+m.Model), query) {
			continue
		}
		count++
		idx, m := i, m
		rowCard("voice-model-"+m.ID, func() {
			ui.Row().Style(style.Gap(gapInline), style.Align(style.Center), style.Wrap(true)).Children(func() {
				ui.Text(voiceModelLabel(m)).Style(style.FontSize(fsBody), style.FontWeight(style.Bold))
				neutralChip(backend.VoiceKindLabel(m.Kind))
				neutralChip(backend.VoiceDeploymentLabel(m.Deployment))
				neutralChip(backend.VoiceProtocolLabel(m.Protocol))
				ui.Spacer()
				cardFlat(locales.Text("编辑")).Disabled(s.busy).OnClick(func() { s.open(idx) })
				cardDanger(locales.Text("删除")).Disabled(s.busy).OnClick(func() { a.deleteVoiceModel(idx) })
			})
			lines := s.rowLines(m)
			fieldNote(lines.providerLine, a.secondaryInk())
			if lines.modelLine != "" {
				fieldNote(lines.modelLine, a.secondaryInk())
			}
		})
	}
	if count == 0 {
		// count only counts search hits, so it cannot answer "is anything configured?".
		// A typo used to hide every row behind 尚未配置语音模型 and read as lost config.
		if len(s.models) == 0 {
			emptyState(locales.Text("尚未配置语音模型"), "", a.secondaryInk())
		} else {
			emptyState(locales.Text("没有匹配的语音模型"), locales.Text("清空上方搜索框可查看全部语音模型。"), a.secondaryInk())
		}
	}
}

func (a *desktop) voiceModelsDialog() {
	a.ensureVoiceModels()
	s := a.voiceModels
	if !s.formOpen {
		return
	}
	title := locales.Text("编辑语音模型")
	if s.editing < 0 {
		title = locales.Text("添加语音模型")
	}
	// One shape check per frame: it derives the auth chrome and the deployment label,
	// so asking for it three times per frame was pure waste. The body and the footer
	// are separate closures, so it has to live outside both.
	verified := a.endpointVerified(s)
	a.formDialog(&s.formOpen, widthModal, 680, title, "", func() {
		protocol, _ := backend.VoiceProtocolSpec(s.draft.Protocol)
		ui.Row().Key("voice-kind-row").Style(style.Gap(gapField), style.Align(style.Center)).Children(func() {
			fieldLabel(locales.Text("类别"))
			neutralChip(backend.VoiceKindLabel(s.draft.Kind))
		})

		uikit.SelectField(&s.preset, s.presetOptions, a.secondaryInk()).Key("voice-preset-select").Label(locales.Text("服务预设")).Style(style.Width(style.Fill)).OnChange(func() {
			preset, ok := backend.VoiceProviderPresetSpec(s.preset)
			if !ok {
				return
			}
			s.presetMode = preset.DefaultMode()
			s.applyVoicePreset(preset, s.presetMode)
			protocol, _ = backend.VoiceProtocolSpec(s.draft.Protocol)
		})

		if preset, ok := backend.VoiceProviderPresetSpec(s.preset); ok && len(preset.Modes) > 0 {
			ui.Row().Key("voice-preset-modes").Style(style.Gap(gapInline), style.Align(style.Center)).Children(func() {
				fieldLabel(locales.Text("模式"))
				for _, mode := range preset.Modes {
					mode := mode
					choiceButton("voice-preset-mode-"+mode.ID, locales.Text(mode.Label), s.presetMode == mode.ID, style.Palette.Accent).OnClick(func() {
						s.presetMode = mode.ID
						s.draft = preset.Apply(s.draft, mode.ID)
						s.endpointState, s.endpointChecked = "", false
						protocol, _ = backend.VoiceProtocolSpec(s.draft.Protocol)
					})
				}
			})
		}
		ui.Row().Key("voice-protocol-chip").Style(style.Gap(gapInline), style.Align(style.Center)).Children(func() {
			neutralChip(backend.VoiceProtocolLabel(s.draft.Protocol))
			if s.draft.Model != "" && protocol.Uses(backend.VoiceFieldModel) {
				neutralChip(s.draft.Model)
			}
			ui.Spacer()
			fieldNote(locales.Text("只需填 API Key"), a.secondaryInk())
		})

		if s.draft.Endpoint != "" && !s.endpointEditing {
			// A preset already points at the right route; editing is opt-in so the
			// common path never risks a typo in the URL.
			ui.Row().Key("voice-endpoint-readonly").Style(style.Gap(gapField), style.Align(style.Center)).Children(func() {
				fieldLabelRequired("Endpoint")

				ui.Text(s.draft.Endpoint).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()), style.Grow(1)).Selectable()
				cardFlat(locales.Text("修改")).OnClick(func() { s.endpointEditing = true })
			})
		} else {
			fieldRowRequired("voice-endpoint", "Endpoint", &s.draft.Endpoint)
		}

		if protocol.Uses(backend.VoiceFieldModel) {
			ui.Column().Style(style.Gap(gapTight)).Children(func() {
				// The label is drawn for every route so the row keeps one shape; only
				// the routes that need a name carry the marker.
				if voiceModelNameRequired(s.draft) {
					fieldLabelRequired(locales.Text("模型名"))
				} else {
					fieldLabel(locales.Text("模型名"))
				}
				ui.Row().Key("voice-model-row").Style(style.Gap(gapField), style.Align(style.End)).Children(func() {
					uikit.ComboboxField(s.draft.Model, s.modelOptions(), locales.Text("模型名"), locales.Text("拉取或手填模型名"), func(value string) { s.draft.Model = value }, a.secondaryInk()).Key("voice-model").Style(style.Grow(1))
					choiceButton("voice-model-all", locales.Text("全部"), s.includeAllModels, style.Palette.Accent).OnClick(func() { s.includeAllModels = !s.includeAllModels })
					flatBusy(locales.Text("拉取模型"), s.fetchBusy, s.fetchBusy || s.busy).OnClick(func() { a.fetchVoiceModelList() })
				})
				if s.fetchNote != "" {
					fieldNote(s.fetchNote, a.secondaryInk())
				}
			})
		}
		if protocol.Uses(backend.VoiceFieldAPIKey) {
			fieldRow("voice-api-key", "API Key", &s.draft.APIKey, true)
		}
		fieldNote(locales.Text("Endpoint 检查不会上传录音；通过后可开始麦克风录音测试。"), a.secondaryInk())
		if s.endpointState != "" {
			fieldNote(s.endpointState, a.secondaryInk())
		}
		if s.endpointChecked && !verified {
			fieldNote(locales.Text("连接参数已修改，请重新测试 Endpoint。"), colDanger())
		}
	}, func() {
		flatBusy(locales.Text("测试 Endpoint"), s.endpointBusy, s.busy || s.endpointBusy || s.testBusy).OnClick(func() { a.testVoiceEndpoint() })
		primaryBusy(locales.Text("测试转写效果"), s.endpointBusy || s.testBusy, s.busy || s.endpointBusy || s.testBusy || !verified).OnClick(func() { a.openVoiceRecorder() })
		flat(locales.Text("取消")).OnClick(func() { a.cancelVoiceRecording(); s.formOpen = false })
		primaryBusy(map[bool]string{true: locales.Text("添加"), false: locales.Text("保存修改")}[s.editing < 0], s.busy, s.busy || s.endpointBusy || s.testBusy || s.recording != nil).OnClick(func() { a.saveVoiceModels() })
	}, func() { a.cancelVoiceRecording() })
}

func (a *desktop) voiceRecorderDialog() {
	s := a.voiceModels
	if s == nil || !s.recorderOpen {
		return
	}
	a.modalCard(&s.recorderOpen, widthModal, func() {
		modalTitle(locales.Text("语音转写测试"), s.draft.Name+" · "+s.draft.Model)
		ui.Column().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(gapSection)).Children(func() {
			ui.Box().Key("voice-recorder-mic").Style(style.Width(68), style.Height(68), style.Radius(34), style.Background(selectionFill(style.Palette.Accent))).Children(func() { iconGlyph("microphone", 32).Style(style.TextColor(style.Palette.Accent)) })
			status := locales.Text("准备录音")
			if s.recording != nil {
				// The elapsed second lives in an atomic, so the clock tick only repaints.
				status = fmt.Sprintf(locales.Text("录音中 · %d 秒 / %d 秒"), s.recordSeconds.Load(), int(voiceCaptureMaxDuration/time.Second))
			} else if s.testBusy {
				status = locales.Text("正在识别录音…")
			} else if s.recordState != "" {
				status = s.recordState
			}
			ui.Text(status).Style(style.FontSize(fsBody), style.FontWeight(style.Bold))
			voiceWaveform(s, a.currentPalette().accent, colLine(a))
			fieldNote(locales.Text("点击开始后实时显示麦克风波形，最长录音 20 秒；停止后显示转写结果。"), a.secondaryInk())
		})

		if s.transcript != "" {
			card("voice-transcript-result", func() {
				sectionTitle(locales.Text("识别结果"))
				ui.Text(s.transcript).Style(style.FontSize(fsBody)).Selectable()
			})
		}
		ui.Row().Style(style.Gap(gapField), style.Justify(style.End)).Children(func() {
			if s.recording != nil {
				primaryBusy(locales.Text("停止并转写"), s.testBusy, s.testBusy).OnClick(func() { a.stopVoiceRecording() })
			} else if s.testBusy {
				primaryBusy(locales.Text("正在处理…"), true, true)
			} else {
				primary(locales.Text("开始录音")).Disabled(!a.endpointVerified(s)).OnClick(func() { a.testVoiceModel() })
			}
			flat(locales.Text("关闭")).OnClick(func() { a.cancelVoiceRecording(); s.recorderOpen = false })
		})
	}, func() {
		a.cancelVoiceRecording()
		s.recorderOpen = false
	})
}

func voiceWaveform(s *voiceModelsState, accent, line style.Color) {
	active := s.recording != nil
	ui.Box().Key("voice-input-waveform").Style(style.Width(style.Fill), style.Height(94), style.Radius(radiusCard), style.Background(style.Palette.Surface)).Draw(func(p *ui.Painter, r ui.Rect) {
		if active {
			p.AnimationFrameRate(30)
		}
		mid := r.Y + r.H/2
		p.Line(r.X+10, mid, r.X+r.W-10, mid, 1, line)
		gap := float32(3)
		barWidth := max(float32(2), (r.W-24-float32(voiceWaveBars-1)*gap)/voiceWaveBars)
		filled := s.wave.filled()
		for i := 0; i < voiceWaveBars; i++ {
			// Bars grow from the right, so the newest sample is the rightmost one.
			level := s.wave.level(voiceWaveBars - 1 - i)
			if i < voiceWaveBars-filled {
				level = 0
			}
			h := float32(3) + level*(r.H-18)
			x := r.X + 12 + float32(i)*(barWidth+gap)
			p.Fill(ui.Rect{X: x, Y: mid - h/2, W: barWidth, H: h}, accent, barWidth/2)
		}
	})
}
