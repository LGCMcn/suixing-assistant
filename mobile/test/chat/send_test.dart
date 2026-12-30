import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import '../../lib/bridge.dart';
import 'fixture.dart';

void main() {
  late FakeBridge bridge;
  setUp(() {
    bridge = FakeBridge();
    bridge.handlers['chat/send'] = (_) => {'ThreadID': 'one', 'TurnID': 't'};
    bridge.handlers['chat/watch'] = (_) => {'Turn': turn('t', '结束')};
  });

  testWidgets('仅显示允许的模型，切换连接新建对话并丢弃旧草稿和上下文', (tester) async {
    final old = thread('old');
    bridge.handlers['chat/list'] = (_) => page([old]);
    bridge.handlers['chat/read'] = (_) => snapshot(old, [turn('1', '先前回复')]);
    await mount(tester, bridge);
    await openThread(tester, 'old');
    await tester.enterText(find.byType(TextField), '未发草稿');
    await press(tester, find.text('连接A · 墨竹'));
    expect(find.text('云服务'), findsNothing);
    expect(find.text('不可用'), findsNothing);
    await press(tester, find.text('青松'));
    expect(find.text('先前回复'), findsNothing);
    expect(find.text('未发草稿'), findsNothing);
    await send(tester, '独立请求');
    expect(bridge.calls('chat/send').single, {
      'ID': '',
      'ProfileID': 'B',
      'Model': '青松',
      'Text': '独立请求',
      'RequestID': '00000000-0000-4000-8000-000000000001',
    });
    expect(bridge.calls('profiles/select'), isEmpty);
    expect(find.text('结束'), findsOneWidget);
  });

  testWidgets('没有可用连接时能进设置，有可选模型但没有默认时需手选', (tester) async {
    bridge.state['Profiles'] = [];
    await mount(tester, bridge);
    expect(find.byType(TextField), findsNothing);
    await press(tester, find.text('去设置'));
    expect(bridge.routes, ['settings']);
    bridge.state['Profiles'] = [profile('B', '青松')];
    await mount(tester, bridge);
    expect(find.byType(TextField), findsNothing);
    await press(tester, find.text('选择模型').last);
    await press(tester, find.text('青松'));
    expect(find.byType(TextField), findsOneWidget);
  });

  testWidgets('拒绝空白、UTF-8 超限和 JSON 转义后超限，边界值可以发送', (tester) async {
    await mount(tester, bridge);
    await send(tester, '     ');
    await send(tester, '汉' * 2731);
    expect(bridge.notices.last, contains('8192'));
    await send(tester, '\u0001' * 6000);
    expect(bridge.notices.last, contains('请求上限'));
    expect(bridge.calls('chat/send'), isEmpty);
    await send(tester, '界' * 2730 + 'ab');
    expect(bridge.calls('chat/send'), hasLength(1));
  });

  testWidgets('双击只发一次，watch 从零开始，忽略同版和旧版并整段覆盖', (tester) async {
    final accepted = Completer<Json>();
    bridge.handlers['chat/send'] = (_) => accepted.future;
    final replies = [
      turn('t', '第一段', status: 'running', version: 2),
      turn('t', '过期', status: 'running', version: 1),
      turn('t', '同版本', status: 'running', version: 2),
      turn('t', '第一段和第二段', version: 3),
    ];
    // 只完成当前请求，避免一次推进虚拟时钟跨过多个立即返回的快照。
    final polls = <Completer<Json>>[];
    bridge.handlers['chat/watch'] = (_) {
      final poll = Completer<Json>();
      polls.add(poll);
      return poll.future;
    };
    await mount(tester, bridge);
    await tester.enterText(find.byType(TextField), '发送一次');
    await tester.pump();
    await tester.tap(find.byTooltip('发送'));
    await tester.tap(find.byTooltip('发送'));
    await tester.pump();
    expect(bridge.ids, 1);
    expect(bridge.calls('chat/send'), hasLength(1));
    accepted.complete({'ThreadID': 'one', 'TurnID': 't'});
    await tester.pump();
    await tester.pump();
    expect(bridge.calls('chat/watch').single,
        {'ID': 'one', 'TurnID': 't', 'Version': 0});
    for (var i = 0; i < replies.length; i++) {
      expect(polls, hasLength(i + 1));
      polls[i].complete({'Turn': replies[i]});
      await tester.pump();
      await tester.pump();
      if (i < replies.length - 1) {
        expect(find.text('第一段'), findsOneWidget);
        expect(find.text('过期'), findsNothing);
        expect(find.text('同版本'), findsNothing);
        expect(find.byTooltip('停止回答'), findsOneWidget);
        await tester.pump(const Duration(milliseconds: 400));
      }
    }
    expect(bridge.calls('chat/watch').map((c) => c['Version']), [0, 2, 2, 2]);
    expect(find.text('第一段和第二段'), findsOneWidget);
    expect(find.text('第一段'), findsNothing);
    expect(find.byTooltip('停止回答'), findsNothing);
    await tester.pump(const Duration(seconds: 20));
    expect(bridge.calls('chat/watch'), hasLength(4));
  });

  testWidgets('回执丢失不自动重发，保留输入，用户手动重试复用请求号', (tester) async {
    bridge.handlers['chat/send'] = (_) => throw Exception('网络中断');
    await mount(tester, bridge);
    await send(tester, '请只处理一次');
    await tester.pump(const Duration(minutes: 1));
    expect(find.textContaining('未自动重发'), findsOneWidget);
    expect(find.text('请只处理一次'), findsOneWidget);
    expect(bridge.calls('chat/send'), hasLength(1));
    bridge.handlers['chat/send'] = (_) => {'ThreadID': 'one', 'TurnID': 't'};
    await tapIcon(tester, '发送');
    expect(bridge.calls('chat/send'), hasLength(2));
    expect(bridge.calls('chat/send').first, bridge.calls('chat/send').last);
    expect(bridge.ids, 1);
    expect(find.text('结束'), findsOneWidget);
    bridge.handlers['chat/send'] = (_) => {'ThreadID': 'one', 'TurnID': 'u'};
    bridge.handlers['chat/watch'] = (_) => {'Turn': turn('u', '再次完成')};
    await send(tester, '请只处理一次');
    expect(bridge.ids, 2);
    expect(bridge.calls('chat/send').last['ID'], 'one');
    expect(find.text('再次完成'), findsOneWidget);
  });

  testWidgets('新对话隔离迟到的发送回执，不清空新输入', (tester) async {
    final accepted = Completer<Json>();
    bridge.handlers['chat/send'] = (_) => accepted.future;
    await mount(tester, bridge);
    await send(tester, '上条消息');
    await tapIcon(tester, '新对话');
    await tester.enterText(find.byType(TextField), '新草稿');
    accepted.complete({'ThreadID': 'old', 'TurnID': 't'});
    await tester.pump();
    expect(find.text('上条消息'), findsNothing);
    expect(find.text('新草稿'), findsOneWidget);
    expect(bridge.calls('chat/watch'), isEmpty);
  });
}
