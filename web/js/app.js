(() => {
  // 浏览器只保存表现所需的镜像状态；碰撞、伤害和胜负始终以服务端事件为准。
  const $ = (selector) => document.querySelector(selector);
  const canvas = $("#battle-canvas");
  const context = canvas.getContext("2d");
  const state = {
    socket: null, playerId: "", room: null, battle: null,
    ready: false, request: 0, animating: false, charging: false,
    chargeFrame: 0, chargeStartedAt: 0, chargeSource: "", chargePointerId: null, lastMoveAt: 0,
    chargeScrollX: 0, chargeScrollY: 0,
    controlHoldTimer: 0, controlPointerId: null, controlAction: "", rematchPending: false,
    cheatBuffer: "", cheatLastAt: 0, mysteryArmed: false,
    trajectoriesByPlayer: Object.create(null), anglesByPlayer: Object.create(null),
    aim: { angle: 45, power: 0, direction: 1 },
  };
  const views = { login: $("#login-view"), lobby: $("#lobby-view"), room: $("#room-view") };

  function requestId() {
    state.request += 1;
    return `web-${Date.now()}-${state.request}`;
  }

  function send(type, data = {}) {
    if (!state.socket || state.socket.readyState !== WebSocket.OPEN) {
      notice("服务器尚未连接");
      return false;
    }
    state.socket.send(JSON.stringify({ type, request_id: requestId(), data }));
    return true;
  }

  function connect(name, localGame = false) {
    const scheme = location.protocol === "https:" ? "wss" : "ws";
    const socket = new WebSocket(`${scheme}://${location.host}/ws?version=1`);
    state.socket = socket;
    setConnection("连接中…", false);
    socket.addEventListener("open", () => {
      setConnection("已连接", true);
      send("session.join", { name });
      if (localGame) {
        send("room.local_start");
      } else {
        send("lobby.subscribe");
        show("lobby");
      }
    });
    socket.addEventListener("message", (event) => handle(JSON.parse(event.data)));
    socket.addEventListener("close", () => {
      cancelCharge();
      setConnection("连接已断开", false);
      notice("与服务器的连接已断开，请刷新页面重试");
    });
    socket.addEventListener("error", () => notice("无法连接服务器"));
  }

  function handle(message) {
    switch (message.type) {
      case "session.joined":
        state.playerId = message.data.player_id;
        break;
      case "lobby.snapshot":
        renderRooms(message.data.rooms || []);
        break;
      case "room.snapshot":
        state.room = message.data;
        renderRoom();
        show("room");
        if (message.data.battle) setBattle(message.data.battle);
        break;
      case "game.started":
        resetRematchButton();
        state.mysteryArmed = false;
        state.trajectoriesByPlayer = Object.create(null);
        state.room = message.data.room;
        renderRoom();
        show("room");
        if (message.data.room.battle) setBattle(message.data.room.battle);
        break;
      case "game.shot_resolved":
        if (controlsPlayer(message.data.shooter_id) && message.data.mystery) {
          state.mysteryArmed = false;
        }
        animateShot(message.data);
        break;
      case "game.cheat_activated":
        state.mysteryArmed = true;
        notice("神秘外挂已装载：下一发已被强化");
        drawBattle();
        break;
      case "game.player_moved":
        applyMovement(message.data.player);
        break;
      case "error":
        resetRematchButton();
        stopControlHold();
        notice(message.message || "操作失败");
        state.animating = false;
        updateFireAvailability();
        break;
    }
  }

  function renderRooms(rooms) {
    const list = $("#room-list");
    if (!rooms.length) {
      list.innerHTML = '<div class="empty">当前没有房间，创建一个开始游戏。</div>';
      return;
    }
    list.replaceChildren(...rooms.map((room) => {
      const card = document.createElement("article");
      card.className = "room-card";
      card.innerHTML = `<h3></h3><p></p><button type="button"></button>`;
      card.querySelector("h3").textContent = room.name;
      const stateLabel = { waiting: "等待中", playing: "游戏中", finished: "已结束" }[room.state] || room.state;
      card.querySelector("p").textContent = `${room.player_count}/${room.max_players} 人 · ${stateLabel}`;
      const button = card.querySelector("button");
      button.textContent = room.joinable ? "加入房间" : "不可加入";
      button.disabled = !room.joinable;
      button.addEventListener("click", () => send("room.join", { room_id: room.id }));
      return card;
    }));
  }

  function renderRoom() {
    const room = state.room;
    if (!room) return;
    $("#current-room-name").textContent = room.name;
    const stateLabel = { waiting: "等待中", playing: "游戏中", finished: "已结束" }[room.state] || room.state;
    const playerCount = room.local && room.battle ? room.battle.players.length : room.players.length;
    $("#current-room-meta").textContent = `${playerCount}/${room.max_players} 人 · ${stateLabel}`;
    const me = room.players.find((player) => player.id === state.playerId);
    state.ready = Boolean(me?.ready);
    $("#ready-button").textContent = state.ready ? "取消准备" : "准备";
    $("#ready-button").classList.toggle("hidden", room.state !== "waiting");
    $("#start-button").classList.toggle("hidden", !me?.owner || room.state !== "waiting");
    $("#start-button").disabled = room.state !== "waiting";
    $("#rematch-button").classList.toggle("hidden", !me?.owner || room.state !== "finished");
    $("#rematch-button").disabled = state.rematchPending;
    $("#rematch-button").textContent = state.rematchPending ? "正在开局…" : "再来一局";
    $("#battle-view").classList.toggle("hidden", !room.battle);
    $("#waiting-panel").classList.toggle("hidden", room.state !== "waiting");

    const displayedPlayers = room.local && room.battle
      ? room.battle.players.map((player) => ({ ...player, localBattlePlayer: true }))
      : room.players;
    $("#player-list").replaceChildren(...displayedPlayers.map((player) => {
      const row = document.createElement("div");
      row.className = "player";
      const name = document.createElement("span");
      name.textContent = player.name;
      if (player.owner) name.insertAdjacentHTML("beforeend", '<span class="badge">房主</span>');
      const ready = document.createElement("span");
      if (player.localBattlePlayer) {
        const current = room.battle.current_turn === player.id;
        ready.className = current ? "ready" : "muted";
        ready.textContent = current ? "当前回合" : "等待";
      } else {
        ready.className = player.ready ? "ready" : "muted";
        ready.textContent = player.ready ? "已准备" : "未准备";
      }
      row.append(name, ready);
      return row;
    }));
  }

  function setBattle(battle) {
    state.battle = battle;
    state.animating = false;
    const me = battle.players.find((player) => player.id === controlledPlayerID());
    if (me) setAim(savedAngle(), me.direction, false);
    setPower(0);
    $("#battle-view").classList.remove("hidden");
    updateBattleHUD();
    drawBattle();
  }

  function updateBattleHUD() {
    if (!state.battle) return;
    const current = state.battle.players.find((player) => player.id === state.battle.current_turn);
    const me = state.battle.players.find((player) => player.id === controlledPlayerID());
    $("#battle-round").textContent = state.battle.round;
    $("#battle-turn").textContent = current?.name || (state.battle.winner_id ? "对局结束" : "-");
    $("#move-value").textContent = me?.move_points ?? 0;
    if (state.battle.state === "finished") {
      const winner = state.battle.players.find((player) => player.id === state.battle.winner_id);
      notice(winner ? `${winner.name} 获胜` : "对局结束");
    }
    updateFireAvailability();
  }

  function updateFireAvailability() {
    const available = canControl();
    if (!available || state.charging) stopControlHold();
    $("#charge-button").disabled = !available;
    document.querySelectorAll("[data-action]").forEach((button) => {
      button.disabled = !available || state.charging;
    });
  }

  function canControl() {
    if (!state.battle || state.battle.state !== "running" || state.animating) return false;
    return state.room?.local || state.battle.current_turn === state.playerId;
  }

  function controlledPlayerID() {
    if (state.room?.local) return state.battle?.current_turn || "";
    return state.playerId;
  }

  function controlsPlayer(playerID) {
    return state.room?.local || playerID === state.playerId;
  }

  function drawBattle(effects = {}) {
    // effects 仅用于当前动画帧，不会写回权威状态镜像。
    const battle = state.battle;
    if (!battle) return;
    const terrain = effects.terrain || battle.terrain;
    const players = effects.players || battle.players;
    context.setTransform(1, 0, 0, 1, 0, 0);
    context.clearRect(0, 0, canvas.width, canvas.height);
    context.save();
    if (effects.shake) {
      context.translate((Math.random() - 0.5) * effects.shake, (Math.random() - 0.5) * effects.shake);
    }
    const sky = context.createLinearGradient(0, 0, 0, terrain.height);
    sky.addColorStop(0, "#65b8ee");
    sky.addColorStop(0.7, "#b7e2ef");
    sky.addColorStop(1, "#e7c681");
    context.fillStyle = sky;
    context.fillRect(-20, -20, terrain.width + 40, terrain.height + 40);
    drawBackdrop(terrain);

    const palette = terrainPalette(terrain.kind);
    context.fillStyle = palette.ground;
    context.beginPath();
    context.moveTo(0, terrain.height);
    context.lineTo(0, terrain.surface[0]);
    for (let x = 1; x <= terrain.width; x += 2) context.lineTo(x, terrain.surface[x]);
    context.lineTo(terrain.width, terrain.height);
    context.closePath();
    context.fill();
    context.strokeStyle = palette.edge;
    context.lineWidth = 4;
    context.beginPath();
    context.moveTo(0, terrain.surface[0]);
    for (let x = 1; x <= terrain.width; x += 2) context.lineTo(x, terrain.surface[x]);
    context.stroke();

    drawLastTrajectory();
    if (canControl()) drawAimPreview();
    for (const player of players) drawPlayer(player);
    if (state.charging) {
      const chargingPlayer = players.find((player) => player.id === controlledPlayerID());
      if (chargingPlayer?.alive) drawFloatingPowerBar(chargingPlayer);
    }
    if (effects.projectile) drawProjectile(effects.projectile, effects.trail || []);
    if (effects.explosion) drawExplosion(effects.explosion);
    if (effects.damages) drawDamageNumbers(effects.damages, effects.explosion?.progress || 0, players);
    context.restore();
  }

  function terrainPalette(kind) {
    const palettes = {
      dunes: { ground: "#9b7744", edge: "#e0bd69" },
      canyon: { ground: "#704331", edge: "#c57a4d" },
      terraces: { ground: "#42623d", edge: "#8fbd62" },
      twin_peaks: { ground: "#394f42", edge: "#89a87b" },
      peaks: { ground: "#40543a", edge: "#8aa35f" },
      basin: { ground: "#53673b", edge: "#9dbd5a" },
    };
    return palettes[kind] || { ground: "#526d37", edge: "#88a74d" };
  }

  function drawBackdrop(terrain) {
    const seed = Math.abs(Number(terrain.seed) || 1);
    context.save();
    context.globalAlpha = 0.22;
    context.fillStyle = terrain.kind === "canyon" || terrain.kind === "dunes" ? "#8d664e" : "#4d6680";
    context.beginPath();
    context.moveTo(0, 420);
    for (let x = 0; x <= terrain.width; x += 60) {
      const wave = 315 + Math.sin(x * 0.009 + seed % 17) * 42 + Math.sin(x * 0.021) * 25;
      context.lineTo(x, wave);
    }
    context.lineTo(terrain.width, 500);
    context.lineTo(0, 500);
    context.closePath();
    context.fill();

    context.globalAlpha = 0.28;
    context.fillStyle = "#fff";
    for (let index = 0; index < 4; index += 1) {
      const x = ((seed % 997) * (index + 3) + index * 283) % terrain.width;
      const y = 65 + ((seed + index * 47) % 145);
      context.beginPath();
      context.ellipse(x, y, 42, 13, 0, 0, Math.PI * 2);
      context.ellipse(x + 31, y + 2, 29, 10, 0, 0, Math.PI * 2);
      context.ellipse(x - 27, y + 4, 24, 9, 0, 0, Math.PI * 2);
      context.fill();
    }
    context.restore();
  }

  function drawProjectile(projectile, trail) {
    context.save();
    for (let index = 0; index < trail.length; index += 1) {
      const point = trail[index];
      const alpha = (index + 1) / trail.length;
      context.fillStyle = `rgba(75,83,101,${alpha * 0.32})`;
      context.beginPath();
      context.arc(point.x, point.y, 3 + alpha * 4, 0, Math.PI * 2);
      context.fill();
    }
    const glow = context.createRadialGradient(projectile.x, projectile.y, 1, projectile.x, projectile.y, 16);
    glow.addColorStop(0, projectile.mystery ? "rgba(244,224,255,.98)" : "rgba(255,239,161,.95)");
    glow.addColorStop(0.35, projectile.mystery ? "rgba(185,72,255,.82)" : "rgba(255,151,37,.72)");
    glow.addColorStop(1, projectile.mystery ? "rgba(113,23,255,0)" : "rgba(255,95,25,0)");
    context.fillStyle = glow;
    context.beginPath();
    context.arc(projectile.x, projectile.y, 16, 0, Math.PI * 2);
    context.fill();
    context.shadowColor = projectile.mystery ? "#b94dff" : "#ff8b25";
    context.shadowBlur = 9;
    context.fillStyle = "#252a38";
    context.strokeStyle = "#fff0a8";
    context.lineWidth = 2;
    context.beginPath();
    context.arc(projectile.x, projectile.y, 6, 0, Math.PI * 2);
    context.fill();
    context.stroke();
    context.restore();
  }

  function drawLastTrajectory() {
    const trajectory = state.trajectoriesByPlayer[controlledPlayerID()] || [];
    if (trajectory.length < 2) return;
    context.save();
    context.strokeStyle = "rgba(255,255,255,.46)";
    context.lineWidth = 2;
    context.setLineDash([7, 9]);
    context.beginPath();
    context.moveTo(trajectory[0].x, trajectory[0].y);
    for (let index = 1; index < trajectory.length; index += 1) {
      context.lineTo(trajectory[index].x, trajectory[index].y);
    }
    context.stroke();
    context.restore();
  }

  function drawExplosion(explosion) {
    const progress = Math.max(0, Math.min(1, explosion.progress));
    const expansion = 1 - Math.pow(1 - progress, 3);
    const fade = 1 - Math.max(0, (progress - 0.58) / 0.42);
    const radius = explosion.radius * expansion;
    context.save();

    context.strokeStyle = `rgba(255,246,190,${0.8 * (1 - progress)})`;
    context.lineWidth = 7 * (1 - progress) + 1;
    context.beginPath();
    context.arc(explosion.x, explosion.y, explosion.radius * (0.45 + progress * 1.15), 0, Math.PI * 2);
    context.stroke();

    const glow = context.createRadialGradient(explosion.x, explosion.y, 0, explosion.x, explosion.y, Math.max(1, radius));
    glow.addColorStop(0, explosion.mystery ? `rgba(255,240,255,${fade})` : `rgba(255,255,224,${fade})`);
    glow.addColorStop(0.22, explosion.mystery ? `rgba(201,98,255,${fade * 0.95})` : `rgba(255,205,62,${fade * 0.95})`);
    glow.addColorStop(0.58, explosion.mystery ? `rgba(104,37,229,${fade * 0.82})` : `rgba(241,77,24,${fade * 0.82})`);
    glow.addColorStop(1, explosion.mystery ? "rgba(35,10,75,0)" : "rgba(91,33,30,0)");
    context.fillStyle = glow;
    context.beginPath();
    context.arc(explosion.x, explosion.y, radius, 0, Math.PI * 2);
    context.fill();

    for (let index = 0; index < 28; index += 1) {
      const angle = index * 2.399963;
      const speed = 0.45 + ((index * 37) % 100) / 100;
      const distance = explosion.radius * progress * speed * 1.45;
      const x = explosion.x + Math.cos(angle) * distance;
      const y = explosion.y + Math.sin(angle) * distance + progress * progress * 34;
      const size = 2 + ((index * 13) % 7) * (1 - progress);
      context.fillStyle = index % 3 === 0
        ? `rgba(65,55,53,${fade * 0.65})`
        : explosion.mystery
          ? `rgba(202,102,255,${fade * 0.9})`
          : `rgba(255,135,35,${fade * 0.9})`;
      context.beginPath();
      context.arc(x, y, size, 0, Math.PI * 2);
      context.fill();
    }
    context.restore();
  }

  function drawDamageNumbers(damages, progress, players) {
    if (progress < 0.28) return;
    const reveal = Math.min(1, (progress - 0.28) / 0.18);
    const fade = progress > 0.78 ? (1 - progress) / 0.22 : 1;
    for (const damage of damages) {
      const player = players.find((item) => item.id === damage.player_id);
      if (!player) continue;
      context.save();
      context.globalAlpha = Math.max(0, reveal * fade);
      context.textAlign = "center";
      context.font = "900 27px system-ui";
      context.lineWidth = 5;
      context.strokeStyle = "rgba(35,20,22,.8)";
      context.fillStyle = damage.killed ? "#fff0a8" : "#ff5e67";
      const text = damage.killed ? `-${damage.amount}  击倒` : `-${damage.amount}`;
      const y = player.y - 42 - progress * 42;
      context.strokeText(text, player.x, y);
      context.fillText(text, player.x, y);
      context.restore();
    }
  }

  function drawPlayer(player) {
    context.save();
    context.globalAlpha = player.alive ? 1 : 0.28;
    const isCurrent = state.battle.current_turn === player.id;
    context.fillStyle = "rgba(27,32,42,.28)";
    context.beginPath();
    context.ellipse(player.x, player.y + 17, 21, 7, 0, 0, Math.PI * 2);
    context.fill();
    const body = context.createRadialGradient(player.x - 5, player.y - 7, 2, player.x, player.y, 19);
    if ((!state.room?.local && player.id === state.playerId) || (state.room?.local && player.id.endsWith(":1p"))) {
      body.addColorStop(0, "#ffe08a");
      body.addColorStop(1, "#e88b0c");
    } else {
      body.addColorStop(0, "#ff9aa6");
      body.addColorStop(1, "#c93e55");
    }
    context.fillStyle = body;
    context.strokeStyle = isCurrent ? "#fff" : "#2d2530";
    context.lineWidth = isCurrent ? 4 : 2;
    context.beginPath();
    context.arc(player.x, player.y, 16, 0, Math.PI * 2);
    context.fill();
    context.stroke();
    context.fillStyle = "rgba(15,18,28,.8)";
    context.fillRect(player.x - 25, player.y - 37, 50, 7);
    context.fillStyle = player.hp > 35 ? "#52d79a" : "#ec5d6f";
    context.fillRect(player.x - 25, player.y - 37, Math.max(0, player.hp) / 2, 7);
    context.font = "13px system-ui";
    context.textAlign = "center";
    context.fillStyle = "#172033";
    context.fillText(player.name, player.x, player.y - 45);
    if (player.id === controlledPlayerID() && state.mysteryArmed) {
      context.strokeStyle = "rgba(202,105,255,.9)";
      context.lineWidth = 3;
      context.shadowColor = "#b94dff";
      context.shadowBlur = 13;
      context.beginPath();
      context.arc(player.x, player.y, 23, 0, Math.PI * 2);
      context.stroke();
    }
    context.restore();
  }

  function drawFloatingPowerBar(player) {
    const width = 116;
    const height = 15;
    const gap = 30;
    const placeRight = player.x + gap + width < state.battle.terrain.width - 10;
    const x = placeRight ? player.x + gap : player.x - gap - width;
    const y = player.y - 10;
    const fillWidth = width * state.aim.power / 100;

    context.save();
    context.strokeStyle = "rgba(255,255,255,.55)";
    context.lineWidth = 2;
    context.beginPath();
    context.moveTo(player.x + (placeRight ? 17 : -17), player.y);
    context.lineTo(placeRight ? x : x + width, y + height / 2);
    context.stroke();

    roundedRectPath(x - 3, y - 3, width + 6, height + 6, 7);
    context.fillStyle = "rgba(10,15,27,.9)";
    context.fill();
    context.strokeStyle = "rgba(255,255,255,.76)";
    context.lineWidth = 2;
    context.stroke();

    if (fillWidth > 0) {
      const gradient = context.createLinearGradient(x, 0, x + width, 0);
      gradient.addColorStop(0, "#4ce39b");
      gradient.addColorStop(0.65, "#ffd05a");
      gradient.addColorStop(1, "#ff5268");
      context.fillStyle = gradient;
      context.shadowColor = state.aim.power > 80 ? "#ff5368" : "transparent";
      context.shadowBlur = state.aim.power > 80 ? 10 : 0;
      context.fillRect(x, y, fillWidth, height);
    }

    context.shadowBlur = 0;
    context.strokeStyle = "rgba(255,255,255,.2)";
    context.lineWidth = 1;
    for (let step = 1; step < 10; step += 1) {
      const tickX = x + width * step / 10;
      context.beginPath();
      context.moveTo(tickX, y);
      context.lineTo(tickX, y + height);
      context.stroke();
    }

    context.fillStyle = "#fff";
    context.font = "800 13px system-ui";
    context.textAlign = placeRight ? "left" : "right";
    context.fillText(`力度 ${state.aim.power}`, placeRight ? x : x + width, y - 8);
    context.restore();
  }

  function roundedRectPath(x, y, width, height, radius) {
    const right = x + width;
    const bottom = y + height;
    context.beginPath();
    context.moveTo(x + radius, y);
    context.lineTo(right - radius, y);
    context.quadraticCurveTo(right, y, right, y + radius);
    context.lineTo(right, bottom - radius);
    context.quadraticCurveTo(right, bottom, right - radius, bottom);
    context.lineTo(x + radius, bottom);
    context.quadraticCurveTo(x, bottom, x, bottom - radius);
    context.lineTo(x, y + radius);
    context.quadraticCurveTo(x, y, x + radius, y);
    context.closePath();
  }

  function animateShot(result) {
    if (!state.battle || !result.trajectory?.length) return;
    state.animating = true;
    updateFireAvailability();
    const points = result.trajectory;
    const trail = [];
    const flightDuration = Math.max(480, Math.min(3800, (points.length - 1) * 18));
    let flightStartedAt = 0;

    function flightFrame(time) {
      if (!flightStartedAt) flightStartedAt = time;
      const progress = Math.min(1, (time - flightStartedAt) / flightDuration);
      const position = interpolateTrajectory(points, progress);
      trail.push(position);
      if (trail.length > 16) trail.shift();
      drawBattle({ projectile: { ...position, mystery: result.mystery }, trail });
      if (progress < 1) {
        requestAnimationFrame(flightFrame);
      } else if (result.explosion) {
        requestAnimationFrame(explosionFrame);
      } else {
        finishShot(result);
      }
    }

    let explosionStartedAt = 0;
    function explosionFrame(time) {
      if (!explosionStartedAt) explosionStartedAt = time;
      const progress = Math.min(1, (time - explosionStartedAt) / 760);
      const shake = progress < 0.48 ? (1 - progress / 0.48) * 15 : 0;
      // 弹坑在爆炸扩张阶段逐步过渡到服务端返回的最终高度图，避免动画结束后跳变。
      const terrainProgress = smoothStep(clamp01((progress - 0.08) / 0.58));
      const settleProgress = smoothStep(clamp01((progress - 0.42) / 0.5));
      drawBattle({
        terrain: interpolateTerrain(state.battle.terrain, result.terrain, terrainProgress),
        players: interpolatePlayers(state.battle.players, result.players, settleProgress),
        explosion: { ...result.explosion, radius: result.explosion_radius, progress, mystery: result.mystery },
        damages: result.damages,
        shake,
      });
      if (progress < 1) {
        requestAnimationFrame(explosionFrame);
      } else {
        finishShot(result);
      }
    }

    requestAnimationFrame(flightFrame);
  }

  function interpolateTrajectory(points, progress) {
    const position = progress * (points.length - 1);
    const left = Math.floor(position);
    const right = Math.min(points.length - 1, left + 1);
    const fraction = position - left;
    return {
      x: points[left].x + (points[right].x - points[left].x) * fraction,
      y: points[left].y + (points[right].y - points[left].y) * fraction,
    };
  }

  function interpolateTerrain(source, target, progress) {
    if (!target || progress <= 0) return source;
    if (progress >= 1) return target;
    return {
      ...target,
      surface: source.surface.map((height, index) =>
        height + (target.surface[index] - height) * progress),
    };
  }

  function interpolatePlayers(source, target, progress) {
    if (!target || progress <= 0) return source;
    if (progress >= 1) return target;
    return source.map((player) => {
      const finalPlayer = target.find((item) => item.id === player.id);
      if (!finalPlayer) return player;
      return {
        ...player,
        x: player.x + (finalPlayer.x - player.x) * progress,
        y: player.y + (finalPlayer.y - player.y) * progress,
        hp: Math.round(player.hp + (finalPlayer.hp - player.hp) * progress),
        alive: progress < 0.92 ? player.alive : finalPlayer.alive,
      };
    });
  }

  function clamp01(value) {
    return Math.max(0, Math.min(1, value));
  }

  function smoothStep(value) {
    return value * value * (3 - 2 * value);
  }

  function finishShot(result) {
    state.battle = {
      ...state.battle,
      state: result.game_over ? "finished" : "running",
      terrain: result.terrain,
      players: result.players,
      current_turn: result.next_turn,
      turn_deadline: result.turn_deadline,
      round: result.round,
      winner_id: result.winner_id || "",
    };
    state.animating = false;
    // 每个客户端只记录自己的上一发轨迹，其他玩家的轨迹不会留下参考线。
    if (controlsPlayer(result.shooter_id)) {
      state.trajectoriesByPlayer[result.shooter_id] = result.trajectory || [];
    }
    if (state.room) {
      state.room.state = result.game_over ? "finished" : state.room.state;
      state.room.battle = state.battle;
      renderRoom();
    }
    const me = state.battle.players.find((player) => player.id === controlledPlayerID());
    if (me && canControl()) setAim(savedAngle(), me.direction, false);
    setPower(0);
    updateBattleHUD();
    drawBattle();
  }

  function setAim(angle, direction, redraw = true) {
    state.aim.angle = Math.max(5, Math.min(85, Math.round(angle)));
    state.aim.direction = direction < 0 ? -1 : 1;
    const playerID = controlledPlayerID();
    if (playerID) state.anglesByPlayer[playerID] = state.aim.angle;
    $("#angle-value").textContent = `${state.aim.angle}°`;
    if (redraw) drawBattle();
  }

  function savedAngle() {
    return state.anglesByPlayer[controlledPlayerID()] ?? 45;
  }

  function setPower(power) {
    state.aim.power = Math.max(0, Math.min(100, Math.round(power)));
    $("#power-value").textContent = state.aim.power;
  }

  function adjustAngle(delta) {
    if (!canControl() || state.charging) return;
    setAim(state.aim.angle + delta, state.aim.direction);
  }

  function move(direction) {
    if (!canControl() || state.charging) return;
    const now = performance.now();
    if (now - state.lastMoveAt < 90) return;
    state.lastMoveAt = now;
    send("game.move", { direction });
  }

  function runControlAction(action) {
    if (action === "angle-up") adjustAngle(1);
    if (action === "angle-down") adjustAngle(-1);
    if (action === "move-left") move(-1);
    if (action === "move-right") move(1);
  }

  function startControlHold(event, action) {
    event.preventDefault();
    if (!canControl() || state.charging) return;
    stopControlHold();
    state.controlAction = action;
    state.controlPointerId = event.pointerId;
    event.currentTarget.setPointerCapture?.(event.pointerId);
    runControlAction(action);

    // 首次按下保留精确单步；持续按住 260ms 后进入连续调整。
    state.controlHoldTimer = window.setTimeout(function repeat() {
      if (!state.controlAction || !canControl() || state.charging) {
        stopControlHold();
        return;
      }
      runControlAction(state.controlAction);
      const interval = state.controlAction.startsWith("angle-") ? 55 : 110;
      state.controlHoldTimer = window.setTimeout(repeat, interval);
    }, 260);
  }

  function stopControlHold(event) {
    if (event?.pointerId !== undefined && state.controlPointerId !== event.pointerId) return;
    clearTimeout(state.controlHoldTimer);
    state.controlHoldTimer = 0;
    state.controlPointerId = null;
    state.controlAction = "";
  }

  function resetRematchButton() {
    state.rematchPending = false;
    $("#rematch-button").disabled = false;
    $("#rematch-button").textContent = "再来一局";
  }

  function applyMovement(player) {
    if (!state.battle) return;
    const index = state.battle.players.findIndex((item) => item.id === player.id);
    if (index < 0) return;
    state.battle.players[index] = player;
    if (player.id === controlledPlayerID()) {
      state.aim.direction = player.direction;
      $("#move-value").textContent = player.move_points;
    }
    drawBattle();
  }

  function startCharge(event, source) {
    event?.preventDefault();
    if (!canControl() || state.charging) return;
    if (event?.pointerId !== undefined && event.currentTarget?.setPointerCapture) {
      event.currentTarget.setPointerCapture(event.pointerId);
    }
    state.charging = true;
    state.chargeSource = source;
    state.chargePointerId = event?.pointerId ?? null;
    if (source === "keyboard") {
      state.chargeScrollX = window.scrollX;
      state.chargeScrollY = window.scrollY;
      if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
    }
    state.chargeStartedAt = performance.now();
    setPower(1);
    $("#charge-button").classList.add("charging");
    $("#charge-button").textContent = "松开发射";
    updateFireAvailability();

    function chargeFrame(now) {
      if (!state.charging) return;
      if (state.chargeSource === "keyboard") {
        window.scrollTo(state.chargeScrollX, state.chargeScrollY);
      }
      const distance = ((now - state.chargeStartedAt) / 18) % 198;
      const power = distance <= 99 ? 1 + distance : 199 - distance;
      setPower(power);
      drawBattle();
      state.chargeFrame = requestAnimationFrame(chargeFrame);
    }
    state.chargeFrame = requestAnimationFrame(chargeFrame);
  }

  function releaseCharge(event, source) {
    event?.preventDefault();
    if (!state.charging || state.chargeSource !== source) return;
    if (source === "pointer" && event?.pointerId !== undefined && event.pointerId !== state.chargePointerId) return;
    state.charging = false;
    state.chargeSource = "";
    state.chargePointerId = null;
    if (source === "keyboard") window.scrollTo(state.chargeScrollX, state.chargeScrollY);
    cancelAnimationFrame(state.chargeFrame);
    $("#charge-button").classList.remove("charging");
    $("#charge-button").textContent = "按住蓄力";
    const power = Math.max(1, state.aim.power);
    setPower(power);
    state.animating = true;
    updateFireAvailability();
    drawBattle();
    send("game.fire", { angle: state.aim.angle, power, direction: state.aim.direction });
  }

  function cancelCharge(source = "") {
    if (!state.charging || (source && state.chargeSource !== source)) return;
    const activeSource = state.chargeSource;
    state.charging = false;
    state.chargeSource = "";
    state.chargePointerId = null;
    cancelAnimationFrame(state.chargeFrame);
    setPower(0);
    $("#charge-button").classList.remove("charging");
    $("#charge-button").textContent = "按住蓄力";
    if (activeSource === "keyboard") window.scrollTo(state.chargeScrollX, state.chargeScrollY);
    updateFireAvailability();
    drawBattle();
  }

  function drawAimPreview() {
    const player = state.battle.players.find((item) => item.id === controlledPlayerID());
    if (!player?.alive) return;
    const radians = state.aim.angle * Math.PI / 180;
    const direction = state.aim.direction;
    const guideLength = 76;
    const endX = player.x + Math.cos(radians) * guideLength * direction;
    const endY = player.y - Math.sin(radians) * guideLength;

    context.save();
    context.strokeStyle = "rgba(255,255,255,.9)";
    context.lineWidth = 3;
    context.setLineDash([8, 6]);
    context.beginPath();
    context.moveTo(player.x, player.y);
    context.lineTo(endX, endY);
    context.stroke();
    context.setLineDash([]);
    context.strokeStyle = "rgba(255,203,99,.9)";
    context.lineWidth = 2;
    context.beginPath();
    context.moveTo(player.x, player.y);
    context.lineTo(player.x + direction * 52, player.y);
    context.stroke();
    context.beginPath();
    if (direction === 1) {
      context.arc(player.x, player.y, 38, 0, -radians, true);
    } else {
      context.arc(player.x, player.y, 38, Math.PI, Math.PI + radians);
    }
    context.stroke();
    context.fillStyle = "#ffbd32";
    context.beginPath();
    context.arc(endX, endY, 7, 0, Math.PI * 2);
    context.fill();
    context.fillStyle = "rgba(20,25,38,.9)";
    context.font = "bold 14px system-ui";
    context.textAlign = "center";
    context.fillText(`${state.aim.angle}°`, endX, endY - 14);
    context.restore();
  }

  function show(view) {
    Object.entries(views).forEach(([name, element]) => element.classList.toggle("hidden", name !== view));
    if (view === "room" && isEditableTarget(document.activeElement)) {
      document.activeElement.blur();
    }
  }

  function isEditableTarget(target) {
    if (!(target instanceof HTMLElement) || target.offsetParent === null) return false;
    return target.matches("input, select, textarea, [contenteditable='true']");
  }

  function isSpaceKey(event) {
    return event.code === "Space" || event.key === " " || event.key === "Spacebar";
  }

  function preventBattleSpaceScroll(event) {
    // 在捕获阶段单独屏蔽浏览器的空格翻页行为，不依赖当前是否轮到玩家。
    // 可见输入框仍保留正常输入空格的能力。
    const battleVisible = !$("#battle-view").classList.contains("hidden");
    if (battleVisible && isSpaceKey(event) && !isEditableTarget(event.target)) {
      event.preventDefault();
      event.returnValue = false;
    }
  }

  function captureMysteryCode(event) {
    if (!canControl() || event.repeat || event.metaKey || event.ctrlKey || event.altKey) return;
    const key = event.key?.toLowerCase();
    if (key !== "a" && key !== "b") {
      state.cheatBuffer = "";
      return;
    }
    const now = performance.now();
    if (now - state.cheatLastAt > 2200) state.cheatBuffer = "";
    state.cheatLastAt = now;
    state.cheatBuffer = (state.cheatBuffer + key).slice(-4);
    if (state.cheatBuffer === "aabb") {
      state.cheatBuffer = "";
      send("game.cheat", { code: "aabb" });
    }
  }

  function setConnection(text, online) {
    const element = $("#connection");
    element.textContent = text;
    element.className = `status ${online ? "online" : "offline"}`;
  }

  let noticeTimer;
  function notice(text) {
    if (!text) return;
    const element = $("#notice");
    element.textContent = text;
    element.classList.remove("hidden");
    clearTimeout(noticeTimer);
    noticeTimer = setTimeout(() => element.classList.add("hidden"), 4000);
  }

  $("#login-form").addEventListener("submit", (event) => {
    event.preventDefault();
    connect($("#nickname").value.trim());
  });
  $("#local-game-button").addEventListener("click", () => {
    connect($("#nickname").value.trim() || "玩家", true);
  });
  $("#create-form").addEventListener("submit", (event) => {
    event.preventDefault();
    send("room.create", { name: $("#room-name").value.trim(), max_players: Number($("#max-players").value) });
  });
  $("#ready-button").addEventListener("click", () => send("room.ready", { ready: !state.ready }));
  $("#start-button").addEventListener("click", () => send("room.start"));
  $("#rematch-button").addEventListener("click", () => {
    if (state.rematchPending) return;
    state.rematchPending = true;
    $("#rematch-button").disabled = true;
    $("#rematch-button").textContent = "正在开局…";
    if (!send("room.restart")) resetRematchButton();
  });
  $("#leave-button").addEventListener("click", () => {
    cancelCharge();
    send("room.leave");
    state.room = null;
    state.battle = null;
    show("lobby");
  });
  document.querySelectorAll("[data-action]").forEach((button) => {
    button.addEventListener("pointerdown", (event) => startControlHold(event, button.dataset.action));
    button.addEventListener("pointerup", stopControlHold);
    button.addEventListener("pointercancel", stopControlHold);
    button.addEventListener("lostpointercapture", stopControlHold);
    // 键盘触发的 click 没有 pointer 过程，保留单步无障碍操作。
    button.addEventListener("click", (event) => {
      if (event.detail === 0) runControlAction(button.dataset.action);
    });
  });
  $("#charge-button").addEventListener("pointerdown", (event) => startCharge(event, "pointer"));
  $("#charge-button").addEventListener("pointerup", (event) => releaseCharge(event, "pointer"));
  $("#charge-button").addEventListener("pointercancel", () => cancelCharge("pointer"));
  $("#charge-button").addEventListener("lostpointercapture", () => cancelCharge("pointer"));

  document.addEventListener("keydown", preventBattleSpaceScroll, { capture: true });
  document.addEventListener("keypress", preventBattleSpaceScroll, { capture: true });
  document.addEventListener("keyup", preventBattleSpaceScroll, { capture: true });

  window.addEventListener("keydown", (event) => {
    if (isEditableTarget(event.target)) return;
    captureMysteryCode(event);
    if (!canControl() && !state.charging) return;
    if (event.code === "ArrowUp") { event.preventDefault(); adjustAngle(1); }
    if (event.code === "ArrowDown") { event.preventDefault(); adjustAngle(-1); }
    if (event.code === "ArrowLeft") { event.preventDefault(); move(-1); }
    if (event.code === "ArrowRight") { event.preventDefault(); move(1); }
    if (isSpaceKey(event) && !event.repeat) startCharge(event, "keyboard");
  });
  window.addEventListener("keyup", (event) => {
    if (isSpaceKey(event)) releaseCharge(event, "keyboard");
  });
  window.addEventListener("blur", () => {
    cancelCharge();
    stopControlHold();
  });
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) {
      cancelCharge();
      stopControlHold();
    }
  });
})();
