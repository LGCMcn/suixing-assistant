import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:suixing_assistant/bridge.dart';
import 'package:suixing_assistant/src/server_form.dart';

void main() {
  testWidgets('phone-sized address form validates locally and prevents double submit',
      (tester) async {
    tester.view.devicePixelRatio = 1;
    tester.view.physicalSize = const Size(360, 740);
    addTearDown(tester.view.reset);
    final attempts = <String>[];
    final pending = Completer<void>();
    await tester.pumpWidget(MaterialApp(
      home: ServerForm(
        initial: '',
        connect: (address) {
          attempts.add(address);
          return pending.future;
        },
      ),
    ));
    final field = find.byType(TextField);
    await tester.enterText(field, 'http://nas.example.org');
    await tester.tap(find.text('连接服务器'));
    await tester.pump();
    expect(attempts, isEmpty);
    expect(find.textContaining('请输入完整 HTTPS'), findsOneWidget);

    await tester.enterText(field, ' HTTPS://NAS.EXAMPLE.ORG:8443/ ');
    await tester.tap(find.text('连接服务器'));
    await tester.pump();
    expect(find.text('正在连接…'), findsOneWidget);
    await tester.tap(find.text('正在连接…'));
    expect(attempts, ['https://nas.example.org:8443']);
    pending.completeError(const ApiException('模拟连接失败'));
    await tester.pumpAndSettle();
    expect(find.text('模拟连接失败'), findsOneWidget);
    expect(find.text('连接服务器'), findsOneWidget);
  });

  testWidgets('small landscape screen with larger text can scroll to retry',
      (tester) async {
    tester.view.devicePixelRatio = 1;
    tester.view.physicalSize = const Size(640, 320);
    addTearDown(tester.view.reset);
    var retried = false;
    await tester.pumpWidget(MaterialApp(
      home: MediaQuery(
        data: const MediaQueryData(textScaler: TextScaler.linear(1.5)),
        child: ServerForm(
          initial: 'https://nas.example.org',
          connect: (_) async {},
          error: '模拟连接失败',
          retry: () => retried = true,
        ),
      ),
    ));
    final retry = find.text('重试上次连接');
    await tester.ensureVisible(retry);
    await tester.pumpAndSettle();
    await tester.tap(retry);
    expect(retried, isTrue);
  });
}
