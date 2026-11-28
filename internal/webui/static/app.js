(() => {
  "use strict";

  const $ = (id) => document.getElementById(id);

  let formInitialized = false;
  let lastLogSeq = 0;
  let toastTimer = null;
  let currentLang = "zh";

  const tr = (zh, en) => (currentLang === "en" ? en : zh);

  function applyStaticLang(lang) {
    currentLang = lang === "en" ? "en" : "zh";
    document.documentElement.lang = currentLang === "en" ? "en" : "zh-CN";
    document.title = tr(
      "QHY Q-Focuser (高精度版) · ASCOM Alpaca 本地控制台",
      "QHY Q-Focuser (High-Precision) · ASCOM Alpaca Console"
    );
    $("btnLangSwitch").textContent = currentLang === "en" ? "中文" : "English";

    for (const el of document.querySelectorAll("[data-zh][data-en]")) {
      el.textContent = currentLang === "en" ? el.dataset.en : el.dataset.zh;
    }
  }

  function showToast(msg, isError = false) {
    const el = $("toastBanner");
    el.textContent = msg;
    el.dataset.error = isError ? "true" : "false";
    el.hidden = false;
    if (toastTimer) clearTimeout(toastTimer);
    toastTimer = setTimeout(() => {
      el.hidden = true;
    }, 4200);
  }

  async function apiPost(path, body = {}) {
    const resp = await fetch(path, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    const data = await resp.json().catch(() => ({ ok: false, error: `HTTP ${resp.status}` }));
    if (!resp.ok || data.ok === false) {
      throw new Error(data.error || `HTTP ${resp.status}`);
    }
    return data;
  }

  function populatePorts(ports, manualPort) {
    const sel = $("selectDetectedPorts");
    const prev = sel.value;
    sel.innerHTML = "";
    if (!ports || ports.length === 0) {
      const opt = document.createElement("option");
      opt.value = manualPort || "COM16";
      opt.textContent = tr("未扫描到串口 (手动输入)", "No COM port detected (manual)");
      sel.appendChild(opt);
      return;
    }
    for (const p of ports) {
      const opt = document.createElement("option");
      opt.value = p.name;
      const tag = p.is_qhy_candidate ? " ★ QHY" : "";
      opt.textContent = `${p.name}${tag} — ${p.friendly_name}`;
      sel.appendChild(opt);
    }
    if ([...sel.options].some((o) => o.value === prev)) {
      sel.value = prev;
    } else if ([...sel.options].some((o) => o.value === manualPort)) {
      sel.value = manualPort;
    }
  }

  function renderState(payload) {
    const {
      config: cfg,
      effective_language,
      state: st,
      ports,
      discovery_hits,
      autostart_supported,
      autostart_enabled,
    } = payload;

    const effLang = effective_language || "zh";
    if (effLang !== currentLang) {
      applyStaticLang(effLang);
      populatePorts(ports, cfg.manual_port);
    }

    $("alpacaEndpointInfo").textContent = tr(
      `ASCOM Alpaca: http://${window.location.host} · Focuser #0 · UDP 发现响应 ${discovery_hits || 0} 次`,
      `ASCOM Alpaca: http://${window.location.host} · Focuser #0 · UDP Discovery Hits: ${discovery_hits || 0}`
    );

    const pill = $("connPill");
    const pillText = $("connPillText");
    if (st.connected) {
      pill.dataset.state = "connected";
      pillText.textContent = tr(`已连接 · ${st.active_port}`, `Connected · ${st.active_port}`);
    } else if (st.reconnecting || st.connecting) {
      pill.dataset.state = "reconnecting";
      pillText.textContent = st.reconnecting
        ? tr("USB 静默重连中...", "USB Reconnecting...")
        : tr("正在握手...", "Handshaking...");
    } else {
      pill.dataset.state = "disconnected";
      pillText.textContent = tr("未连接", "Disconnected");
    }

    $("btnConnect").disabled = st.connected || st.connecting;
    $("btnDisconnect").disabled = !st.connected && !st.reconnecting;

    $("motionBadge").dataset.moving = st.is_moving ? "true" : "false";
    $("motionBadge").textContent = st.is_moving ? tr("MOVING · 移动中", "MOVING") : tr("IDLE · 静止", "IDLE");
    $("valPosition").textContent = st.connected ? String(st.position) : "---";
    $("valTarget").textContent = st.connected ? String(st.target_position) : "---";
    $("valStepSize").textContent = `${Number(st.step_size_microns || 1).toFixed(2)} µm`;
    $("valMaxStep").textContent = String(st.max_step);

    if (st.connected) {
      const microns = (st.position * (st.step_size_microns || 1)).toFixed(1);
      $("valMicrons").textContent = tr(
        `折合行程 ${microns} µm · 软限位 0 ~ ${st.max_step}`,
        `Travel ${microns} µm · Limit 0 ~ ${st.max_step}`
      );
      const pct = Math.max(0, Math.min(100, (st.position / Math.max(1, st.max_step)) * 100));
      $("travelBarFill").style.width = `${pct.toFixed(2)}%`;
    } else {
      $("valMicrons").textContent = `0 ~ ${st.max_step} steps`;
      $("travelBarFill").style.width = "0%";
    }

    const pBadge = $("power12VBadge");
    if (!st.connected || !st.has_telemetry) {
      pBadge.dataset.ok = "false";
      pBadge.textContent = tr("12V 待检测", "12V Waiting");
    } else if (st.has_12v_power) {
      pBadge.dataset.ok = "true";
      pBadge.textContent = st.voltage_is_raw_adc
        ? tr(`12V 供电就绪 (ADC ${st.raw_voltage_adc})`, `12V Hold Ready (ADC ${st.raw_voltage_adc})`)
        : tr(`${st.voltage_v.toFixed(1)}V · 保持力矩就绪`, `${st.voltage_v.toFixed(1)}V · Hold Ready`);
    } else {
      pBadge.dataset.ok = "false";
      pBadge.textContent = tr(`${st.voltage_v.toFixed(1)}V · 仅 USB (需 >11.5V)`, `${st.voltage_v.toFixed(1)}V · USB Only (<11.5V)`);
    }

    $("metaPort").textContent = st.active_port || "-";
    $("metaFW").textContent = st.firmware_version || "-";
    $("metaBoard").textContent = st.board_version || "-";
    $("metaID").textContent = st.device_id || "-";

    const errEl = $("valLastError");
    if (st.last_error) {
      errEl.textContent = `${tr("状态提示", "Notice")}: ${st.last_error}`;
      errEl.hidden = false;
    } else {
      errEl.hidden = true;
    }

    if (st.connected && st.has_telemetry) {
      $("valExtTemp").textContent = st.external_probe_present
        ? `${st.external_temp_c.toFixed(2)} °C`
        : tr("未接探头", "No Probe");
      $("valChipTemp").textContent = `${st.chip_temp_c.toFixed(2)} °C`;
      $("valVoltage").textContent = st.voltage_is_raw_adc
        ? `12V (ADC ${st.raw_voltage_adc})`
        : `${st.voltage_v.toFixed(1)} V`;
    } else {
      $("valExtTemp").textContent = "--";
      $("valChipTemp").textContent = "--";
      $("valVoltage").textContent = "--";
    }

    $("cntTx").textContent = String(st.stats.tx_frames);
    $("cntRx").textContent = String(st.stats.rx_frames);
    $("cntAbsorbed").textContent = String(st.stats.absorbed_frames);
    $("cntRetries").textContent = `${st.stats.retried_commands} / ${st.stats.reconnect_count}`;

    if (!formInitialized) {
      formInitialized = true;
      applyStaticLang(effLang);
      populatePorts(ports, cfg.manual_port);
      $("selectPortMode").value = cfg.port_mode;
      $("inputManualPort").value = cfg.manual_port || "COM16";
      $("chkAutoReconnect").checked = !!cfg.auto_reconnect;
      $("chkAutoConnectStart").checked = !!cfg.auto_connect_on_start;
      $("selectHoldForce").value = String(!!cfg.hold_force_enabled);
      $("inputIHold").value = String(cfg.hold_current_ihold);
      $("inputIRun").value = String(cfg.hold_current_irun);
      $("selectPdnMode").value = String(cfg.pdn_mode);
      $("selectReverse").value = cfg.software_reverse ? "software" : (cfg.reverse ? "hardware" : "normal");
      $("selectSpeed").value = String(cfg.speed);
      $("inputMaxStep").value = String(cfg.max_step);
      $("inputStepSize").value = String(cfg.step_size_microns);
      $("selectTempSource").value = cfg.temperature_source || "auto";
      $("selectTempComp").value = String(!!cfg.temp_comp_enabled);
      $("inputTempCoeff").value = String(cfg.temp_comp_steps_per_degc || 0);
      $("inputTempDeadband").value = String(cfg.temp_comp_threshold_degc || 0.5);
      if (st.connected) {
        $("inputTargetPos").value = String(st.position);
        $("inputSyncPos").value = String(st.position);
      }
    }

    if (autostart_supported) {
      $("rowAutostart").hidden = false;
      if (document.activeElement !== $("chkWindowsAutostart")) {
        $("chkWindowsAutostart").checked = !!autostart_enabled;
      }
    }
    if (cfg && document.activeElement !== $("chkLocalhostOnly")) {
      $("chkLocalhostOnly").checked = cfg.bind_address === "127.0.0.1" || cfg.bind_address === "localhost";
    }

    if (!$("chkPauseLog").checked) {
      renderLogs(st.recent_logs || []);
    }
  }

  function renderLogs(logs) {
    const box = $("frameLogBox");
    if (!logs.length) {
      if (lastLogSeq !== 0) {
        lastLogSeq = 0;
        box.innerHTML = `<div class="log-empty">${tr("等待串口通信帧...", "Waiting for serial JSON frames...")}</div>`;
      }
      return;
    }
    const newestSeq = logs[logs.length - 1].seq;
    if (newestSeq === lastLogSeq) return;
    lastLogSeq = newestSeq;

    const frag = document.createDocumentFragment();
    for (const item of logs) {
      const row = document.createElement("div");
      row.className = "log-line";

      const ts = document.createElement("span");
      ts.className = "log-ts";
      ts.textContent = item.timestamp;

      const dir = document.createElement("span");
      dir.className = "log-dir";
      dir.dataset.dir = item.direction;
      dir.textContent = `[${item.direction}]`;

      const body = document.createElement("span");
      body.textContent = item.payload;

      row.append(ts, dir, body);
      if (item.note) {
        const note = document.createElement("span");
        note.className = "log-note";
        note.textContent = ` (${item.note})`;
        row.appendChild(note);
      }
      frag.appendChild(row);
    }
    box.innerHTML = "";
    box.appendChild(frag);
    box.scrollTop = box.scrollHeight;
  }

  async function refreshState() {
    try {
      const resp = await fetch("/api/local/state");
      if (!resp.ok) return;
      const data = await resp.json();
      if (data && data.ok) {
        renderState(data);
      }
    } catch (_) {}
  }

  function bindEvents() {
    $("btnLangSwitch").addEventListener("click", async () => {
      try {
        const next = currentLang === "en" ? "zh" : "en";
        await apiPost("/api/local/settings", { language: next });
        applyStaticLang(next);
        lastLogSeq = -1;
        await refreshState();
        showToast(tr("已切换界面语言为：简体中文", "Switched UI language to: English"));
      } catch (err) {
        showToast(err.message, true);
      }
    });

    $("selectDetectedPorts").addEventListener("change", (e) => {
      if (e.target.value) {
        $("inputManualPort").value = e.target.value;
      }
    });

    $("btnScanPorts").addEventListener("click", async () => {
      try {
        const res = await apiPost("/api/local/ports/scan");
        populatePorts(res.ports, $("inputManualPort").value);
        showToast(tr(`已刷新串口列表，发现 ${(res.ports || []).length} 个候选端口`, `Scanned ${(res.ports || []).length} serial port(s)`));
      } catch (err) {
        showToast(err.message, true);
      }
    });

    $("btnConnect").addEventListener("click", async () => {
      try {
        await apiPost("/api/local/connect", {
          port_mode: $("selectPortMode").value,
          manual_port: $("inputManualPort").value.trim(),
        });
        await refreshState();
        showToast(tr("已成功连接 Q-Focuser 电调", "Connected to QHY Q-Focuser"));
      } catch (err) {
        showToast(err.message, true);
      }
    });

    $("btnDisconnect").addEventListener("click", async () => {
      try {
        await apiPost("/api/local/disconnect");
        await refreshState();
        showToast(tr("已断开电调连接", "Disconnected from focuser"));
      } catch (err) {
        showToast(err.message, true);
      }
    });

    const triggerHalt = async () => {
      try {
        await apiPost("/api/local/halt");
        await refreshState();
        showToast(tr("已发送急停指令 (HALT)", "Emergency HALT sent"));
      } catch (err) {
        showToast(`${tr("急停失败", "Halt failed")}: ${err.message}`, true);
      }
    };
    $("btnTopHalt").addEventListener("click", triggerHalt);
    window.addEventListener("keydown", (e) => {
      if (e.key === "Escape") triggerHalt();
    });

    for (const btn of document.querySelectorAll("[data-jog]")) {
      btn.addEventListener("click", async () => {
        const delta = parseInt(btn.dataset.jog, 10);
        try {
          await apiPost("/api/local/move", { relative: delta });
          await refreshState();
        } catch (err) {
          showToast(err.message, true);
        }
      });
    }

    $("btnMoveAbs").addEventListener("click", async () => {
      const target = parseInt($("inputTargetPos").value, 10);
      if (Number.isNaN(target)) return showToast(tr("请输入有效的目标步数", "Invalid target position"), true);
      try {
        await apiPost("/api/local/move", { target });
        await refreshState();
        showToast(tr(`开始移动到目标位置 ${target}`, `Moving to position ${target}`));
      } catch (err) {
        showToast(err.message, true);
      }
    });

    $("btnSyncPos").addEventListener("click", async () => {
      const position = parseInt($("inputSyncPos").value, 10);
      if (Number.isNaN(position)) return showToast(tr("请输入有效的同步步数", "Invalid position"), true);
      try {
        await apiPost("/api/local/sync", { position });
        $("inputTargetPos").value = String(position);
        await refreshState();
        showToast(tr(`当前位置已重设为 ${position}`, `Current position set to ${position}`));
      } catch (err) {
        showToast(err.message, true);
      }
    });

    $("btnApplyMotor").addEventListener("click", async () => {
      try {
        const maxStep = parseInt($("inputMaxStep").value, 10);
        const stepSize = parseFloat($("inputStepSize").value);
        await apiPost("/api/local/settings", {
          max_step: maxStep,
          max_increment: maxStep,
          step_size_microns: stepSize,
        });
        await apiPost("/api/local/motor", {
          hold_force_enabled: $("selectHoldForce").value === "true",
          hold_current_ihold: parseInt($("inputIHold").value, 10),
          hold_current_irun: parseInt($("inputIRun").value, 10),
          pdn_mode: parseInt($("selectPdnMode").value, 10),
          reverse: $("selectReverse").value === "hardware",
          software_reverse: $("selectReverse").value === "software",
          speed: parseInt($("selectSpeed").value, 10),
        });
        await refreshState();
        showToast(tr("电机方向、速度、保持电流与限位参数已保存并下发", "Motor, hold torque & MaxStep settings applied"));
      } catch (err) {
        showToast(err.message, true);
      }
    });

    $("selectReverse").addEventListener("change", async () => {
      try {
        const mode = $("selectReverse").value;
        await apiPost("/api/local/motor", {
          reverse: mode === "hardware",
          software_reverse: mode === "software",
        });
        await refreshState();
        showToast(tr("已实时切换电机运动方向", "Motor direction updated"));
      } catch (err) {
        showToast(err.message, true);
      }
    });

    $("chkLocalhostOnly").addEventListener("change", async () => {
      try {
        const bind = $("chkLocalhostOnly").checked ? "127.0.0.1" : "0.0.0.0";
        await apiPost("/api/local/settings", { bind_address: bind });
        showToast(
          bind === "127.0.0.1"
            ? tr("已切换为仅本机 127.0.0.1 监听（外部网络已禁止访问）", "Switched to 127.0.0.1 Localhost Security Mode")
            : tr("已切换为局域网 0.0.0.0 开放监听", "Switched to 0.0.0.0 LAN open listener")
        );
      } catch (err) {
        showToast(err.message, true);
      }
    });

    $("btnSaveTempSettings").addEventListener("click", async () => {
      try {
        const body = {
          bind_address: $("chkLocalhostOnly").checked ? "127.0.0.1" : "0.0.0.0",
          port_mode: $("selectPortMode").value,
          manual_port: $("inputManualPort").value.trim(),
          auto_reconnect: $("chkAutoReconnect").checked,
          auto_connect_on_start: $("chkAutoConnectStart").checked,
          temperature_source: $("selectTempSource").value,
          temp_comp_enabled: $("selectTempComp").value === "true",
          temp_comp_steps_per_degc: parseFloat($("inputTempCoeff").value) || 0,
          temp_comp_threshold_degc: parseFloat($("inputTempDeadband").value) || 0.5,
        };
        if (!$("rowAutostart").hidden) {
          body.autostart_enabled = $("chkWindowsAutostart").checked;
        }
        await apiPost("/api/local/settings", body);
        await refreshState();
        showToast(tr("串口策略、温度补偿与自愈参数已保存", "Serial, TempComp & reconnect settings saved"));
      } catch (err) {
        showToast(err.message, true);
      }
    });

    $("btnClearLogs").addEventListener("click", async () => {
      await apiPost("/api/local/logs/clear").catch(() => {});
      lastLogSeq = -1;
      await refreshState();
    });
  }

  bindEvents();
  refreshState();
  setInterval(refreshState, 400);
})();
