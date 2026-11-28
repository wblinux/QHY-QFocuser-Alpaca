(() => {
  "use strict";

  const $ = (id) => document.getElementById(id);

  let formInitialized = false;
  let lastLogSeq = 0;
  let toastTimer = null;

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
      throw new Error(data.error || `请求失败 (${resp.status})`);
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
      opt.textContent = "未扫描到串口 (手动输入)";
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
    const { config: cfg, state: st, ports, discovery_hits, autostart_supported, autostart_enabled } = payload;

    $("alpacaEndpointInfo").textContent =
      `ASCOM Alpaca: http://${window.location.host} · Focuser #0 · UDP 发现响应 ${discovery_hits || 0} 次`;

    // Connection pill
    const pill = $("connPill");
    const pillText = $("connPillText");
    if (st.connected) {
      pill.dataset.state = "connected";
      pillText.textContent = `已连接 · ${st.active_port}`;
    } else if (st.reconnecting || st.connecting) {
      pill.dataset.state = "reconnecting";
      pillText.textContent = st.reconnecting ? "USB 静默重连中..." : "正在握手...";
    } else {
      pill.dataset.state = "disconnected";
      pillText.textContent = "未连接";
    }

    $("btnConnect").disabled = st.connected || st.connecting;
    $("btnDisconnect").disabled = !st.connected && !st.reconnecting;

    // Position & Motion
    $("motionBadge").dataset.moving = st.is_moving ? "true" : "false";
    $("motionBadge").textContent = st.is_moving ? "MOVING · 移动中" : "IDLE · 静止";
    $("valPosition").textContent = st.connected ? String(st.position) : "---";
    $("valTarget").textContent = st.connected ? String(st.target_position) : "---";
    $("valStepSize").textContent = `${Number(st.step_size_microns || 1).toFixed(2)} µm`;
    $("valMaxStep").textContent = String(st.max_step);

    if (st.connected) {
      const microns = (st.position * (st.step_size_microns || 1)).toFixed(1);
      $("valMicrons").textContent = `折合行程 ${microns} µm · 软限位 0 ~ ${st.max_step}`;
      const pct = Math.max(0, Math.min(100, (st.position / Math.max(1, st.max_step)) * 100));
      $("travelBarFill").style.width = `${pct.toFixed(2)}%`;
    } else {
      $("valMicrons").textContent = `软限位 0 ~ ${st.max_step} steps`;
      $("travelBarFill").style.width = "0%";
    }

    // 12V & Hold Torque status
    const pBadge = $("power12VBadge");
    if (!st.connected || !st.has_telemetry) {
      pBadge.dataset.ok = "false";
      pBadge.textContent = "12V 待检测";
    } else if (st.has_12v_power) {
      pBadge.dataset.ok = "true";
      pBadge.textContent = st.voltage_is_raw_adc
        ? `12V 供电就绪 (ADC ${st.raw_voltage_adc})`
        : `${st.voltage_v.toFixed(1)}V · 保持力矩就绪`;
    } else {
      pBadge.dataset.ok = "false";
      pBadge.textContent = `${st.voltage_v.toFixed(1)}V · 仅 USB 供电 (需 >11.5V)`;
    }

    // Hardware metadata & errors
    $("metaPort").textContent = st.active_port || "-";
    $("metaFW").textContent = st.firmware_version || "-";
    $("metaBoard").textContent = st.board_version || "-";
    $("metaID").textContent = st.device_id || "-";

    const errEl = $("valLastError");
    if (st.last_error) {
      errEl.textContent = `最近状态提示: ${st.last_error}`;
      errEl.hidden = false;
    } else {
      errEl.hidden = true;
    }

    // Sensors
    if (st.connected && st.has_telemetry) {
      $("valExtTemp").textContent = st.external_probe_present ? `${st.external_temp_c.toFixed(2)} °C` : "未接探头";
      $("valChipTemp").textContent = `${st.chip_temp_c.toFixed(2)} °C`;
      $("valVoltage").textContent = st.voltage_is_raw_adc ? `12V (ADC ${st.raw_voltage_adc})` : `${st.voltage_v.toFixed(1)} V`;
    } else {
      $("valExtTemp").textContent = "--";
      $("valChipTemp").textContent = "--";
      $("valVoltage").textContent = "--";
    }

    // Counters
    $("cntTx").textContent = String(st.stats.tx_frames);
    $("cntRx").textContent = String(st.stats.rx_frames);
    $("cntAbsorbed").textContent = String(st.stats.absorbed_frames);
    $("cntRetries").textContent = `${st.stats.retried_commands} / ${st.stats.reconnect_count}`;

    // Initialize editable controls once (don't clobber while user types)
    if (!formInitialized) {
      formInitialized = true;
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

    // Render Ring Log unless paused
    if (!$("chkPauseLog").checked) {
      renderLogs(st.recent_logs || []);
    }
  }

  function renderLogs(logs) {
    const box = $("frameLogBox");
    if (!logs.length) {
      if (lastLogSeq !== 0) {
        lastLogSeq = 0;
        box.innerHTML = '<div class="log-empty">等待串口通信帧...</div>';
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
    } catch (_) {
      // Server temporarily unreachable
    }
  }

  function bindEvents() {
    $("selectDetectedPorts").addEventListener("change", (e) => {
      if (e.target.value) {
        $("inputManualPort").value = e.target.value;
      }
    });

    $("btnScanPorts").addEventListener("click", async () => {
      try {
        const res = await apiPost("/api/local/ports/scan");
        populatePorts(res.ports, $("inputManualPort").value);
        showToast(`已刷新串口列表，发现 ${(res.ports || []).length} 个候选端口`);
      } catch (err) {
        showToast(err.message, true);
      }
    });

    $("btnConnect").addEventListener("click", async () => {
      try {
        const mode = $("selectPortMode").value;
        const manual = $("inputManualPort").value.trim();
        await apiPost("/api/local/connect", { port_mode: mode, manual_port: manual });
        await refreshState();
        const st = $("valPosition").textContent;
        $("inputTargetPos").value = st !== "---" ? st : "5000";
        $("inputSyncPos").value = st !== "---" ? st : "5000";
        showToast("QHY Q-Focuser 握手连接成功");
      } catch (err) {
        showToast(`连接失败: ${err.message}`, true);
        await refreshState();
      }
    });

    $("btnDisconnect").addEventListener("click", async () => {
      try {
        await apiPost("/api/local/disconnect");
        await refreshState();
        showToast("已断开电调连接");
      } catch (err) {
        showToast(err.message, true);
      }
    });

    const triggerHalt = async () => {
      try {
        await apiPost("/api/local/halt");
        await refreshState();
        showToast("已发送急停指令 (HALT)");
      } catch (err) {
        showToast(`急停失败: ${err.message}`, true);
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
      if (Number.isNaN(target)) return showToast("请输入有效的目标步数", true);
      try {
        await apiPost("/api/local/move", { target });
        await refreshState();
        showToast(`开始移动到目标位置 ${target}`);
      } catch (err) {
        showToast(err.message, true);
      }
    });

    $("btnSyncPos").addEventListener("click", async () => {
      const position = parseInt($("inputSyncPos").value, 10);
      if (Number.isNaN(position)) return showToast("请输入有效的同步步数", true);
      try {
        await apiPost("/api/local/sync", { position });
        $("inputTargetPos").value = String(position);
        await refreshState();
        showToast(`当前位置已同步校准为 ${position}`);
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
        showToast("电机方向、速度、保持电流与限位参数已保存并下发");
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
        showToast("已实时切换电机运动方向");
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
            ? "已切换为仅本机 127.0.0.1 监听（外部网络已禁止访问）"
            : "已切换为局域网 0.0.0.0 开放监听"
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
        showToast("串口策略、温度补偿与自愈参数已保存");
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
