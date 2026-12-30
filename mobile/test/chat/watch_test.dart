import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import '../../lib/bridge.dart';
import 'fixture.dart';

void main() {
  late FakeBridge bridge;
  late Completer<Json> reply;
  final running = thread('甲', active: 't');

  setUp(() {
    bridge = FakeBridge();
    reply = Completer<Json>.sync();
    bridge.handlers['chat/list'] = (_) => page([running]);
    bridge.handlers['chat/read'] = (_) => snapshot(running, [
      turn('t', '部分回答', status: 'running', version: 6),
    ]);
    bridge.handlers['chat/watch'] = (_) => reply.future;
  });

  testWidgets('读到进行中快照后从已知版本继续，停止确认不代替服务端终态', (tester) async {
    bridge.handlers['chat/stop'] = (_) => {'ok': true};
    await mount(tester, bridge);
    await openThread(tester, '甲');
    expect(bridge.calls('chat/watch').single,
        {'ID': '甲', 'TurnID': 't', 'Version': 6});
    await tester.tap(find.byTooltip('停止回答'));
    await tester.tap(find.byTooltip('停止回答'));
    await tester.pump();
    expect(bridge.calls('chat/stop').single, {'ID': '甲', 'TurnID': 't'});
    expect(find.byTooltip('正在停止'), findsOneWidget);
    expect(find.text('已停止'), findsNothing);
    reply.complete({'Turn': turn('t', '保留部分', status: 'stopped', version: 7)});
    await tester.pump();
    expect(find.text('保留部分'), findsOneWidget);
    expect(find.text('部分回答'), findsNothing);
    expect(find.text('已停止'), findsOneWidget);
    expect(find.byTooltip('发送'), findsOneWidget);
    expect(bridge.calls('chat/send'), isEmpty);
  });

  testWidgets('停止失败仍可停止，终态后迟到的停止失败不污染页面', (tester) async {
    bridge.handlers['chat/stop'] = (_) => throw Exception('暂时离线');
    await mount(tester, bridge);
    await openThread(tester, '甲');
    await tapIcon(tester, '停止回答');
    expect(bridge.notices.single, contains('暂时离线'));
    final lateStop = Completer<Json>();
    bridge.handlers['chat/stop'] = (_) => lateStop.future;
    await tapIcon(tester, '停止回答');
    reply.complete({'Turn': turn('t', '完成', version: 7)});
    await tester.pump();
    lateStop.completeError(Exception('旧错误'));
    await tester.pump();
    expect(bridge.notices, hasLength(1));
    expect(find.text('完成'), findsOneWidget);
  });

  testWidgets('断网指数退避，按同一版本重连，绝不重发', (tester) async {
    bridge.handlers['chat/watch'] = (_) => throw Exception('离线');
    await mount(tester, bridge);
    await openThread(tester, '甲');
    expect(find.text('部分回答'), findsOneWidget);
    expect(find.byTooltip('停止回答'), findsOneWidget);
    expect(find.text('立即重连'), findsOneWidget);
    await tester.pump(const Duration(milliseconds: 999));
    expect(bridge.calls('chat/watch'), hasLength(1));
    await tester.pump(const Duration(milliseconds: 1));
    expect(bridge.calls('chat/watch'), hasLength(2));
    bridge.handlers['chat/watch'] = (_) => {'Turn': turn('t', '最终内容', version: 7)};
    await tester.pump(const Duration(seconds: 1));
    expect(bridge.calls('chat/watch'), hasLength(2));
    await tester.pump(const Duration(seconds: 1));
    expect(bridge.calls('chat/watch').map((c) => c['Version']), [6, 6, 6]);
    expect(find.text('最终内容'), findsOneWidget);
    expect(find.text('立即重连'), findsNothing);
    expect(bridge.calls('chat/send'), isEmpty);
  });

  testWidgets('手动重连重新读取，错误的轮次不会替换快照', (tester) async {
    bridge.handlers['chat/watch'] = (_) => {'Turn': turn('其他', '错误回复', version: 9)};
    await mount(tester, bridge);
    await openThread(tester, '甲');
    expect(find.text('错误回复'), findsNothing);
    bridge.handlers['chat/read'] = (_) => snapshot(thread('甲'), [
      turn('t', '重新读取', version: 8),
    ]);
    await press(tester, find.text('立即重连'));
    await tester.pump(const Duration(seconds: 10));
    expect(find.text('重新读取'), findsOneWidget);
    expect(bridge.calls('chat/read'), hasLength(2));
    expect(bridge.calls('chat/watch'), hasLength(1));
  });

  testWidgets('轮询无回包时在超时后恢复，原请求的迟到回复被丢弃', (tester) async {
    await mount(tester, bridge);
    await openThread(tester, '甲');
    await tester.pump(const Duration(seconds: 14));
    expect(bridge.calls('chat/watch'), hasLength(1));
    await tester.pump(const Duration(seconds: 1));
    expect(find.text('立即重连'), findsOneWidget);
    bridge.handlers['chat/watch'] = (_) => {'Turn': turn('t', '恢复成功', version: 8)};
    await tester.pump(const Duration(seconds: 1));
    expect(bridge.calls('chat/watch').map((c) => c['Version']), [6, 6]);
    reply.complete({'Turn': turn('t', '超时的旧回复', version: 7)});
    await tester.pump();
    expect(find.text('恢复成功'), findsOneWidget);
    expect(find.text('超时的旧回复'), findsNothing);
    expect(bridge.calls('chat/send'), isEmpty);
  });

  testWidgets('后台不再轮询，前台按 ID 恢复，旧 watch 回来不回退', (tester) async {
    await mount(tester, bridge);
    await openThread(tester, '甲');
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.inactive);
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.hidden);
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.paused);
    await tester.pump(const Duration(seconds: 30));
    expect(bridge.calls('chat/watch'), hasLength(1));
    bridge.handlers['chat/read'] = (_) => snapshot(thread('甲'), [
      turn('t', '已在后台完成', version: 8),
    ]);
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.hidden);
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.inactive);
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed);
    await tester.pump();
    await tester.pump();
    reply.complete({'Turn': turn('t', '过期消息', version: 7)});
    await tester.pump();
    expect(find.text('已在后台完成'), findsOneWidget);
    expect(find.text('过期消息'), findsNothing);
    expect(bridge.calls('chat/read'), [{'ID': '甲'}, {'ID': '甲'}]);
    expect(bridge.calls('chat/stop'), isEmpty);
    expect(bridge.calls('chat/send'), isEmpty);
  });

  testWidgets('发送回执在后台到达，回到前台恢复新对话而不再推理', (tester) async {
    final sent = Completer<Json>();
    bridge.handlers['chat/send'] = (_) => sent.future;
    await mount(tester, bridge);
    await send(tester, '先离开');
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.inactive);
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.hidden);
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.paused);
    sent.complete({'ThreadID': '甲', 'TurnID': 't'});
    await tester.pump();
    expect(bridge.calls('chat/watch'), isEmpty);
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.hidden);
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.inactive);
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed);
    await tester.pump();
    await tester.pump();
    expect(bridge.calls('chat/read').single, {'ID': '甲'});
    expect(find.text('部分回答'), findsOneWidget);
    expect(bridge.calls('chat/send'), hasLength(1));
    await tester.pumpWidget(const SizedBox.shrink());
    await tester.pump(const Duration(seconds: 16));
    expect(bridge.calls('chat/watch'), hasLength(1));
  });

  testWidgets('同一个 bridge 切账号时销毁草稿，迟到快照和异常均被隔离', (tester) async {
    await mount(tester, bridge);
    await openThread(tester, '甲');
    await tester.enterText(find.byType(TextField), '私有草稿');
    bridge.state['User'] = {'ID': 25};
    await mount(tester, bridge);
    reply.complete({'Turn': turn('t', '其他账号回包', version: 9)});
    await tester.pump();
    expect(find.text('私有草稿'), findsNothing);
    expect(find.text('部分回答'), findsNothing);
    expect(find.text('其他账号回包'), findsNothing);
    expect(bridge.notices, isEmpty);
    expect(bridge.calls('chat/stop'), isEmpty);
  });

  testWidgets('切换模型不停止后台回答，两个对话即使轮次编号相同也不串线', (tester) async {
    await mount(tester, bridge);
    await openThread(tester, '甲');
    await press(tester, find.text('连接A · 墨竹'));
    await press(tester, find.text('青松'));
    bridge.handlers['chat/send'] = (_) => {'ThreadID': '乙', 'TurnID': 't'};
    bridge.handlers['chat/watch'] = (_) => {'Turn': turn('t', '新回答', version: 2)};
    await send(tester, '另一个问题');
    reply.complete({'Turn': turn('t', '旧回答', version: 9)});
    await tester.pump();
    expect(bridge.calls('chat/send').single['ID'], isEmpty);
    expect(bridge.calls('chat/watch').last,
        {'ID': '乙', 'TurnID': 't', 'Version': 0});
    expect(find.text('新回答'), findsOneWidget);
    expect(find.text('旧回答'), findsNothing);
    expect(bridge.calls('chat/stop'), isEmpty);
  });

  testWidgets('重新读取的版本落后时保留已知内容，继续从高版本订阅', (tester) async {
    await mount(tester, bridge);
    await openThread(tester, '甲');
    await tapIcon(tester, '历史对话');
    bridge.handlers['chat/read'] = (_) => snapshot(running, [
      turn('t', '旧内容', status: 'running', version: 4),
    ]);
    await tapIcon(tester, '返回对话');
    expect(find.text('部分回答'), findsOneWidget);
    expect(find.text('旧内容'), findsNothing);
    expect(bridge.calls('chat/watch').map((c) => c['Version']), [6, 6]);
    reply.complete({'Turn': turn('t', '已完成', version: 7)});
    await tester.pump();
    expect(find.text('已完成'), findsOneWidget);
  });

  testWidgets('离开对话和卸载取消重连计时器，服务端继续运行', (tester) async {
    bridge.handlers['chat/watch'] = (_) => throw Exception('离线');
    await mount(tester, bridge);
    await openThread(tester, '甲');
    await tapIcon(tester, '新对话');
    await tester.pump(const Duration(seconds: 30));
    expect(bridge.calls('chat/watch'), hasLength(1));
    await openThread(tester, '甲');
    await tester.pumpWidget(const SizedBox.shrink());
    await tester.pump(const Duration(seconds: 30));
    expect(bridge.calls('chat/watch'), hasLength(2));
    expect(bridge.calls('chat/stop'), isEmpty);
    expect(tester.takeException(), isNull);
  });
}
